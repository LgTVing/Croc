package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/croc/v11/src/tcp"
	"golang.org/x/time/rate"
)

type BenchConfig struct {
	Name   string
	Binary string
	Env    map[string]string
}

type NetScenario struct {
	Name    string
	Mbps    float64
	Dynamic bool // 50 -> 1 -> 50 Mbps profile
}

type Job struct {
	Dataset string
	File    string
	Net     NetScenario
}

type ThrottleProxy struct {
	upLimiter   *rate.Limiter
	downLimiter *rate.Limiter
	wireUp      atomic.Int64
	wireDown    atomic.Int64
	listeners   []net.Listener
	mu          sync.Mutex
	activeConns map[net.Conn]struct{}
	closed      atomic.Bool
}

func startRelayAndProxy(baseRelayPort, baseProxyPort int) (*ThrottleProxy, error) {
	proxyPorts := make([]string, 4)
	for i := 0; i < 4; i++ {
		proxyPorts[i] = strconv.Itoa(baseProxyPort + i + 1)
	}
	banner := strings.Join(proxyPorts, ",")

	// Start control relay (announcing proxy data ports in banner) with high local admission limits
	go func() {
		_ = tcp.RunWithOptionsAsync("127.0.0.1", strconv.Itoa(baseRelayPort), "pass123",
			tcp.WithBanner(banner),
			tcp.WithLogLevel("error"),
			tcp.WithMaxRoomsOpen(10000),
			tcp.WithMaxPendingHandshakes(10000),
			tcp.WithAdmissionLimits(100000, 100000, time.Second),
		)
	}()
	// Start 4 data relay ports
	for i := 1; i <= 4; i++ {
		p := strconv.Itoa(baseRelayPort + i)
		go func(port string) {
			_ = tcp.RunWithOptionsAsync("127.0.0.1", port, "pass123",
				tcp.WithLogLevel("error"),
				tcp.WithMaxRoomsOpen(10000),
				tcp.WithMaxPendingHandshakes(10000),
				tcp.WithAdmissionLimits(100000, 100000, time.Second),
			)
		}(p)
	}

	tp := &ThrottleProxy{
		upLimiter:   rate.NewLimiter(rate.Inf, 64*1024),
		downLimiter: rate.NewLimiter(rate.Inf, 64*1024),
		activeConns: make(map[net.Conn]struct{}),
	}

	for i := 1; i <= 4; i++ {
		listenAddr := fmt.Sprintf("127.0.0.1:%d", baseProxyPort+i)
		targetAddr := fmt.Sprintf("127.0.0.1:%d", baseRelayPort+i)
		ln, err := net.Listen("tcp", listenAddr)
		if err != nil {
			tp.Close()
			return nil, fmt.Errorf("listen %s: %w", listenAddr, err)
		}
		tp.listeners = append(tp.listeners, ln)
		go tp.acceptLoop(ln, targetAddr)
	}

	// Wait briefly for relay ports to listen
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", baseRelayPort), 200*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return tp, nil
}

func (tp *ThrottleProxy) SetRateMbps(mbps float64) {
	if mbps <= 0 {
		tp.upLimiter.SetLimit(rate.Inf)
		tp.downLimiter.SetLimit(rate.Inf)
		return
	}
	bytesPerSec := mbps * 1_000_000.0 / 8.0
	burst := int(bytesPerSec * 0.05) // 50ms burst
	if burst < 4096 {
		burst = 4096
	}
	if burst > 65536 {
		burst = 65536
	}
	tp.upLimiter.SetBurst(burst)
	tp.upLimiter.SetLimit(rate.Limit(bytesPerSec))
	tp.downLimiter.SetBurst(burst)
	tp.downLimiter.SetLimit(rate.Limit(bytesPerSec))
}

func (tp *ThrottleProxy) ResetCounters() {
	tp.wireUp.Store(0)
	tp.wireDown.Store(0)
}

func (tp *ThrottleProxy) trackConn(c net.Conn) {
	tp.mu.Lock()
	tp.activeConns[c] = struct{}{}
	tp.mu.Unlock()
}

func (tp *ThrottleProxy) untrackConn(c net.Conn) {
	tp.mu.Lock()
	delete(tp.activeConns, c)
	tp.mu.Unlock()
}

func (tp *ThrottleProxy) Close() {
	tp.closed.Store(true)
	for _, ln := range tp.listeners {
		_ = ln.Close()
	}
	tp.mu.Lock()
	for c := range tp.activeConns {
		_ = c.Close()
	}
	tp.mu.Unlock()
}

func (tp *ThrottleProxy) acceptLoop(ln net.Listener, targetAddr string) {
	for {
		clientConn, err := ln.Accept()
		if err != nil {
			return
		}
		go func(cc net.Conn) {
			tp.trackConn(cc)
			defer func() {
				_ = cc.Close()
				tp.untrackConn(cc)
			}()
			rc, err := net.DialTimeout("tcp", targetAddr, 5*time.Second)
			if err != nil {
				return
			}
			tp.trackConn(rc)
			defer func() {
				_ = rc.Close()
				tp.untrackConn(rc)
			}()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				tp.copyThrottled(rc, cc, tp.upLimiter, &tp.wireUp)
				if tc, ok := rc.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			go func() {
				defer wg.Done()
				tp.copyThrottled(cc, rc, tp.downLimiter, &tp.wireDown)
				if tc, ok := cc.(*net.TCPConn); ok {
					_ = tc.CloseWrite()
				}
			}()
			wg.Wait()
		}(clientConn)
	}
}

func (tp *ThrottleProxy) copyThrottled(dst, src net.Conn, lim *rate.Limiter, counter *atomic.Int64) {
	buf := make([]byte, 4096)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			// Wait in chunks bounded by limiter burst
			off := 0
			for off < n {
				step := n - off
				b := lim.Burst()
				if b > 0 && step > b {
					step = b
				}
				if werr := lim.WaitN(context.Background(), step); werr != nil {
					return
				}
				wn, werr := dst.Write(buf[off : off+step])
				counter.Add(int64(wn))
				if werr != nil {
					return
				}
				off += step
			}
		}
		if err != nil {
			return
		}
	}
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func runTransfer(relayAddr string, tp *ThrottleProxy, cfg BenchConfig, filePath string, netScen NetScenario, runID string, logDir string) (elapsed float64, wireUp, wireDown int64, fileBytes int64, shaOK bool, err error) {
	srcHash, fSize, err := sha256File(filePath)
	if err != nil {
		return 0, 0, 0, 0, false, err
	}

	tmpDir, err := os.MkdirTemp("", "croc-bench-recv-*")
	if err != nil {
		return 0, 0, 0, fSize, false, err
	}
	defer os.RemoveAll(tmpDir)

	tp.ResetCounters()
	var dynCancel context.CancelFunc
	if netScen.Dynamic {
		tp.SetRateMbps(50)
		var dynCtx context.Context
		dynCtx, dynCancel = context.WithCancel(context.Background())
		go func() {
			// Dynamic 50 -> 1 -> 50 Mbps profile
			select {
			case <-time.After(350 * time.Millisecond):
				tp.SetRateMbps(1)
			case <-dynCtx.Done():
				return
			}
			select {
			case <-time.After(1500 * time.Millisecond):
				tp.SetRateMbps(50)
			case <-dynCtx.Done():
				return
			}
		}()
	} else {
		tp.SetRateMbps(netScen.Mbps)
	}
	defer func() {
		if dynCancel != nil {
			dynCancel()
		}
	}()

	room := fmt.Sprintf("bench-%s-%d", runID, time.Now().UnixNano()%1000000)

	baseEnv := os.Environ()
	for k, v := range cfg.Env {
		if k == "CROC_ADAPT_BW" && v == "AUTO_PROXY" {
			v = fmt.Sprintf("%.2f", netScen.Mbps)
		}
		baseEnv = append(baseEnv, k+"="+v)
	}
	if logDir != "" && cfg.Env["CROC_ADAPT_LOG"] == "1" {
		baseEnv = append(baseEnv, "CROC_ADAPT_LOG_FILE="+filepath.Join(logDir, runID+".csv"))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	sendCmd := exec.CommandContext(ctx, cfg.Binary,
		"--relay", relayAddr,
		"--relay6", "",
		"--quiet",
		"send",
		"--no-local",
		"--transport", "relay",
		"--code", room,
		filePath,
	)
	sendCmd.Env = baseEnv

	recvEnv := append([]string(nil), baseEnv...)
	recvEnv = append(recvEnv, "CROC_SECRET="+room)
	recvCmd := exec.CommandContext(ctx, cfg.Binary,
		"--relay", relayAddr,
		"--relay6", "",
		"--yes",
		"--overwrite",
		"--quiet",
		"--out", tmpDir,
	)
	recvCmd.Env = recvEnv

	var sendOut, recvOut strings.Builder
	sendCmd.Stderr = &sendOut
	recvCmd.Stderr = &recvOut

	t0 := time.Now()
	if err = sendCmd.Start(); err != nil {
		return 0, 0, 0, fSize, false, fmt.Errorf("start sender: %w", err)
	}
	time.Sleep(80 * time.Millisecond)
	if err = recvCmd.Start(); err != nil {
		_ = sendCmd.Process.Kill()
		return 0, 0, 0, fSize, false, fmt.Errorf("start receiver: %w", err)
	}

	var sendErr, recvErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); sendErr = sendCmd.Wait() }()
	go func() { defer wg.Done(); recvErr = recvCmd.Wait() }()
	wg.Wait()
	elapsed = time.Since(t0).Seconds()

	if sendErr != nil || recvErr != nil {
		return elapsed, tp.wireUp.Load(), tp.wireDown.Load(), fSize, false,
			fmt.Errorf("transfer failed (send=%v recv=%v) sendStderr=%q recvStderr=%q", sendErr, recvErr, sendOut.String(), recvOut.String())
	}

	dstPath := filepath.Join(tmpDir, filepath.Base(filePath))
	dstHash, dstSize, err := sha256File(dstPath)
	if err != nil {
		return elapsed, tp.wireUp.Load(), tp.wireDown.Load(), fSize, false, fmt.Errorf("hash recv: %w", err)
	}
	shaOK = (dstHash == srcHash && dstSize == fSize)
	if !shaOK {
		return elapsed, tp.wireUp.Load(), tp.wireDown.Load(), fSize, false,
			fmt.Errorf("SHA-256 MISMATCH: want %s (%dB), got %s (%dB)", srcHash, fSize, dstHash, dstSize)
	}

	return elapsed, tp.wireUp.Load(), tp.wireDown.Load(), fSize, true, nil
}

func buildConfigs(origBin, adaptBin, cfgFilter string) []BenchConfig {
	all := []BenchConfig{
		{
			Name:   "croc-orig",
			Binary: origBin,
			Env:    map[string]string{"CROC_ADAPT": "off"},
		},
		{
			Name:   "croc-v1",
			Binary: adaptBin,
			Env:    map[string]string{"CROC_ADAPT": "v1"},
		},
		{
			Name:   "v2-T3-perfectBW",
			Binary: adaptBin,
			Env: map[string]string{
				"CROC_ADAPT":       "v2",
				"CROC_ADAPT_T1":    "off",
				"CROC_ADAPT_T2":    "off",
				"CROC_ADAPT_T3":    "on",
				"CROC_ADAPT_XFORM": "off",
				"CROC_ADAPT_BW":    "AUTO_PROXY",
			},
		},
		{
			Name:   "v2-core",
			Binary: adaptBin,
			Env: map[string]string{
				"CROC_ADAPT":       "v2",
				"CROC_ADAPT_T1":    "off",
				"CROC_ADAPT_T2":    "on",
				"CROC_ADAPT_T3":    "on",
				"CROC_ADAPT_XFORM": "off",
			},
		},
		{
			Name:   "v2-core-ChunkGate",
			Binary: adaptBin,
			Env: map[string]string{
				"CROC_ADAPT":       "v2",
				"CROC_ADAPT_T1":    "on",
				"CROC_ADAPT_T2":    "on",
				"CROC_ADAPT_T3":    "on",
				"CROC_ADAPT_XFORM": "off",
			},
		},
		{
			Name:   "v2-core-xform",
			Binary: adaptBin,
			Env: map[string]string{
				"CROC_ADAPT":       "v2",
				"CROC_ADAPT_T1":    "off",
				"CROC_ADAPT_T2":    "on",
				"CROC_ADAPT_T3":    "on",
				"CROC_ADAPT_XFORM": "on",
			},
		},
		{
			Name:   "v2-full",
			Binary: adaptBin,
			Env: map[string]string{
				"CROC_ADAPT":       "v2",
				"CROC_ADAPT_T1":    "on",
				"CROC_ADAPT_T2":    "on",
				"CROC_ADAPT_T3":    "on",
				"CROC_ADAPT_XFORM": "on",
			},
		},
	}
	if cfgFilter == "" || cfgFilter == "all" {
		return all
	}
	want := make(map[string]bool)
	for _, s := range strings.Split(cfgFilter, ",") {
		want[strings.TrimSpace(s)] = true
	}
	var out []BenchConfig
	for _, c := range all {
		if want[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

func buildJobs(suite, dataDir string) []Job {
	j := func(ds, fname string, mbps float64) Job {
		return Job{
			Dataset: ds,
			File:    filepath.Join(dataDir, fname),
			Net:     NetScenario{Name: fmt.Sprintf("%.0fMbps", mbps), Mbps: mbps},
		}
	}
	switch suite {
	case "smoke":
		return []Job{
			j("text", "text_2m.bin", 50),
			j("random", "random_1m.bin", 50),
			j("mixed", "mixed_2m.bin", 10),
		}
	case "small1m":
		return []Job{
			j("small_text_512k", "small_text_512k.bin", 1),
			j("small_mixed_512k", "small_mixed_512k.bin", 1),
			j("small_log_256k", "small_log_256k.bin", 1),
		}
	case "dynamic":
		return []Job{
			{Dataset: "text_16m", File: filepath.Join(dataDir, "text_16m.bin"), Net: NetScenario{Name: "dyn_50_1_50", Mbps: 50, Dynamic: true}},
			{Dataset: "mixed_16m", File: filepath.Join(dataDir, "mixed_16m.bin"), Net: NetScenario{Name: "dyn_50_1_50", Mbps: 50, Dynamic: true}},
		}
	case "structured":
		var jobs []Job
		for _, bw := range []float64{10, 50, 500} {
			jobs = append(jobs,
				j("struct_wav16", "struct_wav16_4m.bin", bw),
				j("struct_table28", "struct_table28_4m.bin", bw),
				j("struct_bf16", "struct_bf16_4m.bin", bw),
				j("struct_exe", "struct_exe_4m.bin", bw),
				j("ctrl_csv", "csv_text_4m.csv", bw),
				j("ctrl_text", "text_2m.bin", bw),
				j("ctrl_random", "random_1m.bin", bw),
				j("ctrl_zip", "zip_1m.zip", bw),
			)
		}
		return jobs
	case "ablation":
		return []Job{
			// 1 Mbps (sized so each run finishes in ~2-9s -> 10 rounds stays practical)
			j("text", "small_text_512k.bin", 1),
			j("log", "small_log_256k.bin", 1),
			j("random", "random_1m.bin", 1),
			j("mixed_small", "small_mixed_512k.bin", 1),
			// 10 Mbps
			j("text", "text_2m.bin", 10),
			j("log", "log_2m.bin", 10),
			j("random", "random_1m.bin", 10),
			j("zip", "zip_1m.zip", 10),
			j("mixed", "mixed_2m.bin", 10),
			// 50 Mbps
			j("text", "text_16m.bin", 50),
			j("log", "log_16m.bin", 50),
			j("random", "random_16m.bin", 50),
			j("zip", "zip_16m.zip", 50),
			j("mixed", "mixed_16m.bin", 50),
			// 500 Mbps
			j("text", "text_16m.bin", 500),
			j("log", "log_16m.bin", 500),
			j("random", "random_16m.bin", 500),
			j("zip", "zip_16m.zip", 500),
			j("mixed", "mixed_16m.bin", 500),
			// Dynamic 50 -> 1 -> 50 Mbps
			{Dataset: "mixed", File: filepath.Join(dataDir, "mixed_2m.bin"), Net: NetScenario{Name: "dyn_50_1_50", Mbps: 50, Dynamic: true}},
		}
	default:
		panic("unknown suite: " + suite)
	}
}

func main() {
	suite := flag.String("suite", "smoke", "suite: smoke|small1m|dynamic|structured|ablation")
	configsFlag := flag.String("configs", "croc-orig", "comma-separated config names")
	rounds := flag.Int("rounds", 3, "interleaved rounds per job")
	origBin := flag.String("orig", "./croc-orig.exe", "path to original croc binary")
	adaptBin := flag.String("adapt", "./croc-adapt.exe", "path to adaptive croc binary")
	dataDir := flag.String("data", "bench/data", "dataset directory")
	outCSV := flag.String("out", "bench/results/out.csv", "output CSV path")
	logDir := flag.String("logdir", "", "optional chunk log dir (enables CROC_ADAPT_LOG=1)")
	basePort := flag.Int("port", 21000, "base port for local relay")
	flag.Parse()

	if err := os.MkdirAll(filepath.Dir(*outCSV), 0o755); err != nil {
		panic(err)
	}
	if *logDir != "" {
		_ = os.MkdirAll(*logDir, 0o755)
	}

	tp, err := startRelayAndProxy(*basePort, *basePort+100)
	if err != nil {
		panic(err)
	}
	defer tp.Close()

	relayAddr := fmt.Sprintf("127.0.0.1:%d", *basePort)
	cfgs := buildConfigs(*origBin, *adaptBin, *configsFlag)
	if *logDir != "" {
		for i := range cfgs {
			cfgs[i].Env["CROC_ADAPT_LOG"] = "1"
		}
	}
	jobs := buildJobs(*suite, *dataDir)

	f, err := os.Create(*outCSV)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{
		"suite", "round", "config", "dataset", "file_bytes", "net_profile", "bw_mbps",
		"elapsed_sec", "throughput_mbs", "wire_bytes_up", "wire_bytes_down", "sha256_ok",
		"go_version", "os", "arch", "gomaxprocs", "num_cpu",
	})
	w.Flush()

	fmt.Printf("Running suite=%s configs=%d jobs=%d rounds=%d (Go=%s OS=%s/%s CPU=%d GOMAXPROCS=%d)\n",
		*suite, len(cfgs), len(jobs), *rounds, runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0))

	for _, job := range jobs {
		// Interleaved rounds across configs (Phase 0 rule)
		for r := 1; r <= *rounds; r++ {
			for _, cfg := range cfgs {
				// Skip perfect-BW config on dynamic network (no single true BW)
				if cfg.Name == "v2-T3-perfectBW" && job.Net.Dynamic {
					continue
				}
				runID := fmt.Sprintf("%s_%s_%s_r%d", cfg.Name, job.Dataset, job.Net.Name, r)
				elapsed, wireUp, wireDown, fBytes, shaOK, err := runTransfer(relayAddr, tp, cfg, job.File, job.Net, runID, *logDir)
				if err != nil {
					fmt.Fprintf(os.Stderr, "[ERROR] %s: %v\n", runID, err)
					os.Exit(1)
				}
				tput := (float64(fBytes) / (1024.0 * 1024.0)) / elapsed
				fmt.Printf("  r%02d %-18s %-16s %-12s %6.2f MB/s  (%.2fs, wireUp=%d B, sha=%v)\n",
					r, cfg.Name, job.Dataset, job.Net.Name, tput, elapsed, wireUp, shaOK)

				_ = w.Write([]string{
					*suite,
					strconv.Itoa(r),
					cfg.Name,
					job.Dataset,
					strconv.FormatInt(fBytes, 10),
					job.Net.Name,
					fmt.Sprintf("%.1f", job.Net.Mbps),
					fmt.Sprintf("%.4f", elapsed),
					fmt.Sprintf("%.4f", tput),
					strconv.FormatInt(wireUp, 10),
					strconv.FormatInt(wireDown, 10),
					strconv.FormatBool(shaOK),
					runtime.Version(),
					runtime.GOOS,
					runtime.GOARCH,
					strconv.Itoa(runtime.GOMAXPROCS(0)),
					strconv.Itoa(runtime.NumCPU()),
				})
				w.Flush()
			}
		}
	}
	fmt.Printf("Saved results to %s\n", *outCSV)
}
