package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	outDir := flag.String("out", "bench/data", "output directory for generated datasets")
	srcRoot := flag.String("src", "src", "Go source directory to sample real code/text")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		panic(err)
	}

	// Collect real Go source corpus from the repo itself
	codeCorpus := collectSourceCorpus(*srcRoot)
	if len(codeCorpus) < 64*1024 {
		panic("source corpus too small")
	}

	// 1. Core/Control datasets — small (for 1 Mbps) and large (for 10-500 Mbps)
	writeFile(*outDir, "text_2m.bin", repeatToSize(codeCorpus, 2<<20))
	writeFile(*outDir, "text_16m.bin", repeatToSize(codeCorpus, 16<<20))

	writeFile(*outDir, "log_2m.bin", genLogs(2<<20, 101))
	writeFile(*outDir, "log_16m.bin", genLogs(16<<20, 102))

	writeFile(*outDir, "random_1m.bin", genRandom(1<<20, 201))
	writeFile(*outDir, "random_16m.bin", genRandom(16<<20, 202))

	writeFile(*outDir, "zip_1m.zip", genZip(codeCorpus, 1<<20, 301))
	writeFile(*outDir, "zip_16m.zip", genZip(codeCorpus, 16<<20, 302))

	writeFile(*outDir, "mixed_2m.bin", genMixed(codeCorpus, 2<<20, 401))
	writeFile(*outDir, "mixed_16m.bin", genMixed(codeCorpus, 16<<20, 402))

	// Small files (256 KiB - 1 MiB) specifically for 1 Mbps cold-start tests
	writeFile(*outDir, "small_text_512k.bin", repeatToSize(codeCorpus, 512<<10))
	writeFile(*outDir, "small_mixed_512k.bin", genMixed(codeCorpus, 512<<10, 403))
	writeFile(*outDir, "small_log_256k.bin", genLogs(256<<10, 103))

	// CSV control file
	writeFile(*outDir, "csv_text_4m.csv", genCSVText(4<<20, 501))

	// 2. Structured datasets (for Phase 4 II-lite Go/No-Go evaluation)
	writeFile(*outDir, "struct_wav16_4m.bin", genWAV16(4<<20, 601))
	writeFile(*outDir, "struct_table28_4m.bin", genTable28(4<<20, 602))
	writeFile(*outDir, "struct_bf16_4m.bin", genBF16Weights(4<<20, 603))

	// 3. Adversarial controls for FileProbe (must classify as Identity)
	writeFile(*outDir, "adv_zeros_128k.bin", make([]byte, 128<<10))
	writeFile(*outDir, "adv_random_128k.bin", genRandom(128<<10, 701))
	writeFile(*outDir, "adv_permuted_text_128k.bin", genPermutedText(codeCorpus, 128<<10, 702))
	writeFile(*outDir, "adv_tiny_512b.bin", codeCorpus[:512])

	fmt.Printf("Generated benchmark datasets in %s\n", *outDir)
}

func writeFile(dir, name string, data []byte) {
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		panic(err)
	}
}

func collectSourceCorpus(root string) []byte {
	var buf bytes.Buffer
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".go") || strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".txt") {
			b, err := os.ReadFile(p)
			if err == nil {
				buf.Write(b)
				buf.WriteByte('\n')
			}
		}
		return nil
	})
	return buf.Bytes()
}

func repeatToSize(src []byte, size int) []byte {
	out := make([]byte, size)
	pos := 0
	for pos < size {
		n := copy(out[pos:], src)
		pos += n
	}
	return out
}

func genLogs(size int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	methods := []string{"GET", "POST", "PUT", "DELETE"}
	paths := []string{"/api/v1/transfer", "/api/v1/chunk", "/api/v1/health", "/api/v1/relay/status", "/api/v1/auth/pake"}
	statuses := []int{200, 200, 200, 201, 204, 304, 400, 404, 500}
	var buf bytes.Buffer
	buf.Grow(size + 256)
	ts := int64(1796380000)
	for buf.Len() < size {
		ts += int64(rng.Intn(3))
		fmt.Fprintf(&buf, `{"ts":%d,"level":"INFO","ip":"10.0.%d.%d","method":"%s","path":"%s","status":%d,"bytes":%d,"lat_ms":%.2f,"req_id":"req-%08x"}`+"\n",
			ts, rng.Intn(256), rng.Intn(256),
			methods[rng.Intn(len(methods))],
			paths[rng.Intn(len(paths))],
			statuses[rng.Intn(len(statuses))],
			rng.Intn(65536),
			rng.Float64()*50.0,
			rng.Uint32(),
		)
	}
	return buf.Bytes()[:size]
}

func genRandom(size int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, size)
	rng.Read(out)
	return out
}

func genZip(corpus []byte, targetSize int, seed int64) []byte {
	// Produce an actual valid ZIP containing compressed chunks + random padding inside deflate stream
	rng := rand.New(rand.NewSource(seed))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	idx := 0
	for buf.Len() < targetSize {
		w, err := zw.Create(fmt.Sprintf("blob_%04d.bin", idx))
		if err != nil {
			panic(err)
		}
		// Mix high-entropy random so deflate produces nearly 1:1 incompressible zip payload
		blk := make([]byte, 64<<10)
		rng.Read(blk)
		// sprinkle small slice of corpus
		copy(blk[:1024], corpus[(idx*1024)%len(corpus):])
		_, _ = w.Write(blk)
		idx++
	}
	_ = zw.Close()
	return buf.Bytes()
}

func genMixed(corpus []byte, size int, seed int64) []byte {
	// 5 segments: Text -> Zip -> Log -> Random -> Code (matching agent.md Phase 0)
	seg := size / 5
	var out bytes.Buffer
	out.Grow(size)
	out.Write(repeatToSize(corpus, seg))
	z := genZip(corpus, seg, seed+1)
	if len(z) > seg {
		z = z[:seg]
	}
	out.Write(z)
	if len(z) < seg {
		out.Write(genRandom(seg-len(z), seed+2))
	}
	out.Write(genLogs(seg, seed+3))
	out.Write(genRandom(seg, seed+4))
	rem := size - out.Len()
	out.Write(repeatToSize(corpus[len(corpus)/2:], rem))
	return out.Bytes()[:size]
}

func genCSVText(size int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	cities := []string{"Hanoi", "HoChiMinh", "Danang", "Haiphong", "Cantho", "Hue"}
	var buf bytes.Buffer
	buf.Grow(size + 128)
	buf.WriteString("id,city,temperature,humidity,pressure,status\n")
	for i := 0; buf.Len() < size; i++ {
		fmt.Fprintf(&buf, "%d,%s,%.2f,%.1f,%.1f,OK\n",
			i, cities[rng.Intn(len(cities))], 20.0+rng.Float64()*15.0, 50.0+rng.Float64()*40.0, 1005.0+rng.Float64()*15.0)
	}
	return buf.Bytes()[:size]
}

func genWAV16(size int, seed int64) []byte {
	// 16-bit signed PCM stereo smooth waveforms + slight dither (classic stride-2 / 16-bit sensor data)
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, size)
	samples := size / 2
	for i := 0; i < samples; i++ {
		t := float64(i) / 44100.0
		v := 18000.0*math.Sin(2*math.Pi*440.0*t) + 7000.0*math.Sin(2*math.Pi*880.0*t) + 2000.0*math.Cos(2*math.Pi*110.0*t)
		v += (rng.Float64() - 0.5) * 40.0
		s := int16(v)
		binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
	}
	return out
}

func genTable28(size int, seed int64) []byte {
	// Fixed 28-byte binary telemetry records: [8B ts][4B sensorID][4B f32 temp][4B f32 hum][4B flags][4B seq]
	rng := rand.New(rand.NewSource(seed))
	const rec = 28
	n := size / rec
	out := make([]byte, n*rec)
	ts := uint64(1796380000000)
	temp := float32(25.0)
	hum := float32(65.0)
	for i := 0; i < n; i++ {
		off := i * rec
		ts += uint64(10 + rng.Intn(5))
		temp += (rng.Float32() - 0.5) * 0.05
		hum += (rng.Float32() - 0.5) * 0.1
		binary.LittleEndian.PutUint64(out[off:off+8], ts)
		binary.LittleEndian.PutUint32(out[off+8:off+12], uint32(1000+(i%8)))
		binary.LittleEndian.PutUint32(out[off+12:off+16], math.Float32bits(temp))
		binary.LittleEndian.PutUint32(out[off+16:off+20], math.Float32bits(hum))
		binary.LittleEndian.PutUint32(out[off+20:off+24], 0x00000101)
		binary.LittleEndian.PutUint32(out[off+24:off+28], uint32(i))
	}
	return out
}

func genBF16Weights(size int, seed int64) []byte {
	// Neural network weights N(0, 0.04) encoded in bfloat16 (upper 16 bits of IEEE 754 float32)
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, size)
	n := size / 2
	for i := 0; i < n; i++ {
		f := float32(rng.NormFloat64() * 0.04)
		u := math.Float32bits(f)
		bf16 := uint16(u >> 16)
		binary.LittleEndian.PutUint16(out[2*i:], bf16)
	}
	return out
}

func genPermutedText(corpus []byte, size int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	out := repeatToSize(corpus, size)
	rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}
