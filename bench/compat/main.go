package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
)

func sha256File(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func startRelay(basePort int) string {
	ports := make([]string, 4)
	for i := 0; i < 4; i++ {
		ports[i] = strconv.Itoa(basePort + i + 1)
	}
	banner := strings.Join(ports, ",")
	go func() { _ = tcp.Run("error", "127.0.0.1", strconv.Itoa(basePort), "pass123", banner) }()
	for i := 1; i <= 4; i++ {
		p := strconv.Itoa(basePort + i)
		go func(port string) { _ = tcp.Run("error", "127.0.0.1", port, "pass123") }(p)
	}
	time.Sleep(300 * time.Millisecond)
	return fmt.Sprintf("127.0.0.1:%d", basePort)
}

func runPair(relay, sendBin, recvBin string, sendEnv, recvEnv map[string]string, filePath, outDir string, overwrite bool) error {
	room := fmt.Sprintf("compat-%d", time.Now().UnixNano()%1_000_000_000)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	sEnv := os.Environ()
	for k, v := range sendEnv {
		sEnv = append(sEnv, k+"="+v)
	}
	rEnv := os.Environ()
	for k, v := range recvEnv {
		rEnv = append(rEnv, k+"="+v)
	}
	rEnv = append(rEnv, "CROC_SECRET="+room)

	sendCmd := exec.CommandContext(ctx, sendBin, "--relay", relay, "--relay6", "", "--quiet", "send", "--no-local", "--transport", "relay", "--code", room, filePath)
	sendCmd.Env = sEnv

	recvArgs := []string{"--relay", relay, "--relay6", "", "--yes", "--quiet", "--out", outDir}
	if overwrite {
		recvArgs = append(recvArgs, "--overwrite")
	}
	recvCmd := exec.CommandContext(ctx, recvBin, recvArgs...)
	recvCmd.Env = rEnv
	if !overwrite {
		recvCmd.Stdin = strings.NewReader("y\n")
	}

	var sOut, rOut strings.Builder
	sendCmd.Stderr = &sOut
	recvCmd.Stderr = &rOut

	if err := sendCmd.Start(); err != nil {
		return err
	}
	time.Sleep(80 * time.Millisecond)
	if err := recvCmd.Start(); err != nil {
		_ = sendCmd.Process.Kill()
		return err
	}
	var sErr, rErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); sErr = sendCmd.Wait() }()
	go func() { defer wg.Done(); rErr = recvCmd.Wait() }()
	wg.Wait()
	if sErr != nil || rErr != nil {
		return fmt.Errorf("send=%v (%s) recv=%v (%s)", sErr, sOut.String(), rErr, rOut.String())
	}
	srcH, srcN, err := sha256File(filePath)
	if err != nil {
		return err
	}
	dstH, dstN, err := sha256File(filepath.Join(outDir, filepath.Base(filePath)))
	if err != nil {
		return err
	}
	if srcH != dstH || srcN != dstN {
		return fmt.Errorf("SHA-256 mismatch: src=%s(%d) dst=%s(%d)", srcH, srcN, dstH, dstN)
	}
	return nil
}

func main() {
	relay := startRelay(24000)
	origBin := "./croc-orig.exe"
	adaptBin := "./croc-adapt.exe"
	v2Env := map[string]string{"CROC_ADAPT": "v2", "CROC_ADAPT_T1": "on", "CROC_ADAPT_T2": "on", "CROC_ADAPT_T3": "on", "CROC_ADAPT_XFORM": "on"}
	offEnv := map[string]string{"CROC_ADAPT": "off"}

	tmp, err := os.MkdirTemp("", "croc-compat-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)

	// 1. Backward compat: v2 sender -> orig receiver
	d1 := filepath.Join(tmp, "v2_to_orig")
	_ = os.MkdirAll(d1, 0o755)
	if err := runPair(relay, adaptBin, origBin, v2Env, offEnv, "bench/data/mixed_2m.bin", d1, true); err != nil {
		panic("FAIL v2->orig: " + err.Error())
	}
	fmt.Println("PASS 1/5: Backward compat (v2 sender -> croc-orig receiver) SHA-256 OK")

	// 2. Backward compat: orig sender -> v2 receiver
	d2 := filepath.Join(tmp, "orig_to_v2")
	_ = os.MkdirAll(d2, 0o755)
	if err := runPair(relay, origBin, adaptBin, offEnv, v2Env, "bench/data/mixed_2m.bin", d2, true); err != nil {
		panic("FAIL orig->v2: " + err.Error())
	}
	fmt.Println("PASS 2/5: Backward compat (croc-orig sender -> v2 receiver) SHA-256 OK")

	// 3. Resume mid-file inside a transformed region (struct_table28_4m.bin with II-lite XFORM=on)
	d3 := filepath.Join(tmp, "resume_xform")
	_ = os.MkdirAll(d3, 0o755)
	srcBytes, err := os.ReadFile("bench/data/struct_table28_4m.bin")
	if err != nil {
		panic(err)
	}
	// Create partial file of exact same size with chunks 10..40 and 80..110 zeroed out
	// (croc's MissingChunks treats all-zero 32KiB chunks as missing and requests only those ranges!)
	partial := append([]byte(nil), srcBytes...)
	clear(partial[10*32768 : 40*32768])
	clear(partial[80*32768 : 110*32768])
	if err := os.WriteFile(filepath.Join(d3, "struct_table28_4m.bin"), partial, 0o644); err != nil {
		panic(err)
	}
	if err := runPair(relay, adaptBin, adaptBin, v2Env, v2Env, "bench/data/struct_table28_4m.bin", d3, false); err != nil {
		panic("FAIL resume xform: " + err.Error())
	}
	fmt.Println("PASS 3/5: Resume mid-file with II-lite columnar(28) transform SHA-256 OK")

	// 4. Boundary file sizes: 0 B, 1 B, 32767 B, 32768 B, 32769 B
	d4 := filepath.Join(tmp, "boundaries")
	_ = os.MkdirAll(d4, 0o755)
	for _, sz := range []int{0, 1, 32767, 32768, 32769} {
		inPath := filepath.Join(tmp, fmt.Sprintf("edge_%d.bin", sz))
		content := bytes.Repeat([]byte("boundary-test-croc-adapt!"), (sz/25)+1)[:sz]
		_ = os.WriteFile(inPath, content, 0o644)
		if err := runPair(relay, adaptBin, adaptBin, v2Env, v2Env, inPath, d4, true); err != nil {
			panic(fmt.Sprintf("FAIL edge %dB: %v", sz, err))
		}
	}
	fmt.Println("PASS 4/5: Boundary file sizes (0B, 1B, 32KiB-1, 32KiB, 32KiB+1) SHA-256 OK")

	// 5. Forced codec isolation (CROC_ADAPT_FORCE=s2 and zstd-default)
	d5 := filepath.Join(tmp, "forced")
	_ = os.MkdirAll(d5, 0o755)
	for _, fc := range []string{"raw", "s2", "zstd-default", "zstd-best"} {
		fEnv := map[string]string{"CROC_ADAPT": "v2", "CROC_ADAPT_FORCE": fc}
		if err := runPair(relay, adaptBin, adaptBin, fEnv, v2Env, "bench/data/text_2m.bin", d5, true); err != nil {
			panic(fmt.Sprintf("FAIL forced %s: %v", fc, err))
		}
	}
	fmt.Println("PASS 5/5: Forced codec isolation (raw, s2, zstd-default, zstd-best) SHA-256 OK")
}
