import argparse
import csv
import os
from collections import defaultdict
import numpy as np
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt


def load_csv(path):
    rows = []
    with open(path, newline="", encoding="utf-8") as f:
        for r in csv.DictReader(f):
            r["round"] = int(r["round"])
            r["file_bytes"] = int(r["file_bytes"])
            r["bw_mbps"] = float(r["bw_mbps"])
            r["elapsed_sec"] = float(r["elapsed_sec"])
            r["throughput_mbs"] = float(r["throughput_mbs"])
            r["wire_bytes_up"] = int(r["wire_bytes_up"])
            r["wire_bytes_down"] = int(r["wire_bytes_down"])
            r["sha256_ok"] = r["sha256_ok"].lower() == "true"
            rows.append(r)
    return rows


def bootstrap_ratio_ci(num_vals, den_vals, n_boot=2000, seed=42):
    rng = np.random.default_rng(seed)
    a = np.asarray(num_vals, dtype=float)
    b = np.asarray(den_vals, dtype=float)
    if len(a) == 0 or len(b) == 0:
        return np.nan, np.nan, np.nan
    med = float(np.median(a) / np.median(b))
    idx_a = rng.integers(0, len(a), size=(n_boot, len(a)))
    idx_b = rng.integers(0, len(b), size=(n_boot, len(b)))
    ratios = np.median(a[idx_a], axis=1) / np.median(b[idx_b], axis=1)
    lo, hi = np.percentile(ratios, [2.5, 97.5])
    return med, float(lo), float(hi)


def analyze_gonogo(csv_path, out_dir):
    rows = load_csv(csv_path)
    sha_fail = sum(1 for r in rows if not r["sha256_ok"])
    by_key = defaultdict(list)
    for r in rows:
        by_key[(r["config"], r["dataset"], r["net_profile"])].append(r)

    datasets = sorted(set(r["dataset"] for r in rows))
    nets = sorted(set(r["net_profile"] for r in rows), key=lambda s: float(s.replace("Mbps", "")))

    print(f"=== PHASE 4 GO/NO-GO ANALYSIS ({csv_path}) | rows={len(rows)} sha_fail={sha_fail} ===")
    print(f"{'Dataset':<16} {'Net':<8} {'core MB/s':>10} {'xform MB/s':>11} {'Speedup [95% CI]':>22} {'WireSave%':>10}")

    struct_wire_savings = []
    ctrl_regressions = []
    struct_time_ratios = []

    plot_ds = []
    plot_savings = []
    plot_speedups = []

    for ds in datasets:
        for net in nets:
            c_rows = by_key.get(("v2-core", ds, net), [])
            x_rows = by_key.get(("v2-core-xform", ds, net), [])
            if not c_rows or not x_rows:
                continue
            c_tp = [r["throughput_mbs"] for r in c_rows]
            x_tp = [r["throughput_mbs"] for r in x_rows]
            c_w = [r["wire_bytes_up"] for r in c_rows]
            x_w = [r["wire_bytes_up"] for r in x_rows]

            sp, lo, hi = bootstrap_ratio_ci(x_tp, c_tp)
            wire_save = (1.0 - float(np.median(x_w)) / float(np.median(c_w))) * 100.0
            print(f"{ds:<16} {net:<8} {np.median(c_tp):10.2f} {np.median(x_tp):11.2f} {sp:6.2f}x [{lo:.2f}, {hi:.2f}] {wire_save:+9.2f}%")

            if ds.startswith("struct_"):
                struct_wire_savings.append(wire_save)
                struct_time_ratios.append(sp)
                if net == "10Mbps":
                    plot_ds.append(ds.replace("struct_", ""))
                    plot_savings.append(wire_save)
                    plot_speedups.append(sp)
            elif ds.startswith("ctrl_"):
                # regression in wire bytes (>0 means xform sent more bytes) or time (<1 means slower)
                ctrl_regressions.append((-wire_save, (1.0 - sp) * 100.0, ds, net))

    med_struct_save = float(np.median(struct_wire_savings)) if struct_wire_savings else 0.0
    max_ctrl_wire_reg = max((x[0] for x in ctrl_regressions), default=0.0)
    min_struct_sp = min(struct_time_ratios) if struct_time_ratios else 0.0
    print("\n--- Go/No-Go Gate Summary ---")
    print(f"  Condition 1 (Structured median wire saving >= 5%): {med_struct_save:+.2f}%  -> {'PASS' if med_struct_save >= 5.0 else 'FAIL'}")
    print(f"  Condition 2 (Control max wire regression <= 0.5%): {max_ctrl_wire_reg:+.2f}%  -> {'PASS' if max_ctrl_wire_reg <= 0.5 else 'FAIL'}")
    print(f"  Condition 5 (Structured min speedup ratio):        {min_struct_sp:.2f}x")
    print(f"  Condition 6 (SHA-256 failures):                    {sha_fail}")

    if out_dir and plot_ds:
        os.makedirs(out_dir, exist_ok=True)
        fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(10, 4.2))
        colors = ["#2563eb" if s > 5 else "#94a3b8" for s in plot_savings]
        ax1.bar(plot_ds, plot_savings, color=colors)
        ax1.axhline(5.0, color="#dc2626", linestyle="--", label="Go/No-Go threshold (5%)")
        ax1.set_title("Phase 4 II-lite: Wire Bytes Saved @ 10 Mbps")
        ax1.set_ylabel("Wire Bytes Saved (%)")
        ax1.legend()
        ax1.grid(axis="y", alpha=0.3)

        ax2.bar(plot_ds, plot_speedups, color=colors)
        ax2.axhline(1.0, color="#475569", linestyle="--", label="v2-core baseline (1.0x)")
        ax2.set_title("Phase 4 II-lite: End-to-End Speedup @ 10 Mbps")
        ax2.set_ylabel("Speedup (xform / core)")
        ax2.legend()
        ax2.grid(axis="y", alpha=0.3)

        plt.tight_layout()
        p = os.path.join(out_dir, "fig_phase4_gonogo.png")
        plt.savefig(p, dpi=150)
        plt.close()
        print(f"Saved chart: {p}")


def analyze_ablation(csv_path, out_dir):
    rows = load_csv(csv_path)
    sha_fail = sum(1 for r in rows if not r["sha256_ok"])
    by_key = defaultdict(list)
    for r in rows:
        by_key[(r["config"], r["dataset"], r["net_profile"])].append(r)

    configs = []
    for r in rows:
        if r["config"] not in configs:
            configs.append(r["config"])
    jobs = []
    for r in rows:
        k = (r["dataset"], r["net_profile"])
        if k not in jobs:
            jobs.append(k)

    print(f"=== ABLATION ANALYSIS ({csv_path}) | rows={len(rows)} sha_fail={sha_fail} ===")
    hdr = f"{'Dataset':<13} {'Net':<12}" + "".join(f" {c[:14]:>14}" for c in configs)
    print(hdr)
    print("-" * len(hdr))

    summary_rows = []
    for ds, net in jobs:
        orig_rows = by_key.get(("croc-orig", ds, net), [])
        orig_tp = [r["throughput_mbs"] for r in orig_rows]
        orig_w = [r["wire_bytes_up"] for r in orig_rows]
        line = f"{ds:<13} {net:<12}"
        rec = {"dataset": ds, "net": net}
        for c in configs:
            c_rows = by_key.get((c, ds, net), [])
            if not c_rows:
                line += f" {'N/A':>14}"
                continue
            med_tp = float(np.median([r["throughput_mbs"] for r in c_rows]))
            if c == "croc-orig" or not orig_tp:
                line += f" {med_tp:10.2f} MB/s"
                rec[c] = (med_tp, 1.0, 1.0, 1.0, 1.0)
            else:
                sp, lo, hi = bootstrap_ratio_ci([r["throughput_mbs"] for r in c_rows], orig_tp)
                wr = float(np.median([r["wire_bytes_up"] for r in c_rows]) / np.median(orig_w))
                line += f" {med_tp:6.2f} ({sp:4.2f}x)"
                rec[c] = (med_tp, sp, lo, hi, wr)
        print(line)
        summary_rows.append(rec)

    print("\n--- Detailed Ratios vs croc-orig (Median Speedup [95% CI], Wire Ratio) ---")
    for rec in summary_rows:
        ds, net = rec["dataset"], rec["net"]
        parts = []
        for c in configs:
            if c == "croc-orig" or c not in rec:
                continue
            tp, sp, lo, hi, wr = rec[c]
            parts.append(f"{c}={sp:.2f}x[{lo:.2f}-{hi:.2f}] w={wr:.2f}")
        print(f"  {ds:<12} {net:<11}: " + " | ".join(parts))

    if out_dir:
        os.makedirs(out_dir, exist_ok=True)
        # Plot 1: Speedup vs croc-orig across static networks for key datasets
        static_nets = ["1Mbps", "10Mbps", "50Mbps", "500Mbps"]
        plot_cfgs = [c for c in configs if c != "croc-orig"]
        fig, axes = plt.subplots(2, 2, figsize=(13, 8.5))
        for ax, net in zip(axes.flat, static_nets):
            net_recs = [r for r in summary_rows if r["net"] == net]
            ds_names = [r["dataset"] for r in net_recs]
            x = np.arange(len(ds_names))
            width = 0.8 / max(len(plot_cfgs), 1)
            for idx, c in enumerate(plot_cfgs):
                vals = [r[c][1] if c in r else 0.0 for r in net_recs]
                offset = (idx - (len(plot_cfgs) - 1) / 2.0) * width
                ax.bar(x + offset, vals, width, label=c)
            ax.axhline(1.0, color="#334155", linestyle="--", linewidth=1)
            ax.set_title(f"Speedup vs croc-orig @ {net}")
            ax.set_xticks(x)
            ax.set_xticklabels(ds_names, rotation=15)
            ax.set_ylabel("Speedup (x)")
            ax.grid(axis="y", alpha=0.3)
        handles, labels = axes[0, 0].get_legend_handles_labels()
        fig.legend(handles, labels, loc="upper center", ncol=min(len(plot_cfgs), 5), bbox_to_anchor=(0.5, 0.99))
        plt.tight_layout(rect=[0, 0, 1, 0.93])
        p1 = os.path.join(out_dir, "fig_ablation_speedup.png")
        plt.savefig(p1, dpi=150)
        plt.close()
        print(f"Saved chart: {p1}")

        # Plot 2: Wire bytes ratio @ 50 Mbps
        net_recs = [r for r in summary_rows if r["net"] == "50Mbps"]
        if net_recs:
            fig, ax = plt.subplots(figsize=(9, 4.5))
            ds_names = [r["dataset"] for r in net_recs]
            x = np.arange(len(ds_names))
            width = 0.8 / max(len(plot_cfgs), 1)
            for idx, c in enumerate(plot_cfgs):
                vals = [r[c][4] if c in r else 0.0 for r in net_recs]
                offset = (idx - (len(plot_cfgs) - 1) / 2.0) * width
                ax.bar(x + offset, vals, width, label=c)
            ax.axhline(1.0, color="#334155", linestyle="--", linewidth=1)
            ax.set_title("Wire Bytes Ratio vs croc-orig @ 50 Mbps (Lower is Better)")
            ax.set_xticks(x)
            ax.set_xticklabels(ds_names)
            ax.set_ylabel("Wire Bytes Ratio (config / orig)")
            ax.legend()
            ax.grid(axis="y", alpha=0.3)
            plt.tight_layout()
            p2 = os.path.join(out_dir, "fig_ablation_wire_ratio.png")
            plt.savefig(p2, dpi=150)
            plt.close()
            print(f"Saved chart: {p2}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--mode", choices=["gonogo", "ablation"], required=True)
    ap.add_argument("--csv", required=True)
    ap.add_argument("--out", default="bench/results/charts")
    args = ap.parse_args()
    if args.mode == "gonogo":
        analyze_gonogo(args.csv, args.out)
    else:
        analyze_ablation(args.csv, args.out)


if __name__ == "__main__":
    main()
