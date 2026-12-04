package adapt

import (
	"os"
	"strconv"
	"strings"
)

// Mode controls which adaptive implementation is active.
// Default is ModeOff (exact original croc behavior, per agent.md §0.2 & §6).
type Mode int

const (
	ModeOff Mode = iota
	ModeV1
	ModeV2
)

func (m Mode) String() string {
	switch m {
	case ModeV1:
		return "v1"
	case ModeV2:
		return "v2"
	default:
		return "off"
	}
}

// Config captures all ablation flags defined in agent.md §6.
type Config struct {
	Mode        Mode
	EnableT1    bool    // CROC_ADAPT_T1: ChunkGate (entropy bypass + 2D bucket)
	EnableT2    bool    // CROC_ADAPT_T2: Network estimator (off => fixed FixedBWMbps)
	EnableT3    bool    // CROC_ADAPT_T3: Cost model (off => simple BW-threshold rule)
	EnableXform bool    // CROC_ADAPT_XFORM: II-lite FileProbe + reversible transforms
	FixedBWMbps float64 // CROC_ADAPT_BW: fixed bandwidth in Mbps when T2=off
	HasForce    bool
	ForceCodec  CodecID // CROC_ADAPT_FORCE: force a specific codec
	LogChunks   bool    // CROC_ADAPT_LOG=1
	LogFile     string  // CROC_ADAPT_LOG_FILE (optional path)
	SampleEvery int     // round-robin exploration period N in core (default 16)
}

// LoadConfigFromEnv parses CROC_ADAPT* environment variables per agent.md §6.
func LoadConfigFromEnv() Config {
	cfg := Config{
		Mode:        ModeOff,
		EnableT1:    false,
		EnableT2:    true,
		EnableT3:    true,
		EnableXform: false,
		FixedBWMbps: 50.0,
		SampleEvery: 16,
	}

	switch strings.ToLower(strings.TrimSpace(os.Getenv("CROC_ADAPT"))) {
	case "v1":
		cfg.Mode = ModeV1
	case "v2", "on", "1", "true":
		cfg.Mode = ModeV2
	default:
		cfg.Mode = ModeOff
	}

	if v := os.Getenv("CROC_ADAPT_T1"); v != "" {
		cfg.EnableT1 = parseOnOff(v, cfg.EnableT1)
	}
	if v := os.Getenv("CROC_ADAPT_T2"); v != "" {
		cfg.EnableT2 = parseOnOff(v, cfg.EnableT2)
	}
	if v := os.Getenv("CROC_ADAPT_T3"); v != "" {
		cfg.EnableT3 = parseOnOff(v, cfg.EnableT3)
	}
	if v := os.Getenv("CROC_ADAPT_XFORM"); v != "" {
		cfg.EnableXform = parseOnOff(v, cfg.EnableXform)
	}
	if v := strings.TrimSpace(os.Getenv("CROC_ADAPT_BW")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			cfg.FixedBWMbps = f
		}
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("CROC_ADAPT_FORCE"))); v != "" {
		if id, ok := ParseCodec(v); ok {
			cfg.HasForce = true
			cfg.ForceCodec = id
		}
	}
	if v := strings.TrimSpace(os.Getenv("CROC_ADAPT_LOG")); v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "on") {
		cfg.LogChunks = true
	}
	cfg.LogFile = strings.TrimSpace(os.Getenv("CROC_ADAPT_LOG_FILE"))
	if v := strings.TrimSpace(os.Getenv("CROC_ADAPT_SAMPLE_N")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.SampleEvery = n
		}
	}

	return cfg
}

func parseOnOff(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "1", "true", "yes":
		return true
	case "off", "0", "false", "no":
		return false
	default:
		return def
	}
}
