// Command selftest 是端到端自测驱动：
// 固定种子生成数万包大仓库与数千请求 -> 调用求解器（每请求双跑验证确定性）
// -> 运行锁定/特性控制变体 -> 生成小仓库穷举集与前后对比用例 ->
// 写出 JSON 工件与统计摘要，供 tools/verify.py 独立核对。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"depsolver/internal/diff"
	"depsolver/internal/explain"
	"depsolver/internal/gen"
	"depsolver/internal/repo"
	"depsolver/internal/solver"
)

type variantRecord struct {
	OK            bool                  `json:"ok"`
	DurationMS    int64                 `json:"duration_ms"`
	Attempts      int64                 `json:"attempts"`
	Backtracks    int64                 `json:"backtracks"`
	ConflictTitle string                `json:"conflict_title,omitempty"`
	Explanation   *explain.Explanation  `json:"explanation,omitempty"`
}

type record struct {
	ID            string                `json:"id"`
	Tags          []string              `json:"tags"`
	Planted       *gen.PlantedInfo     `json:"planted,omitempty"`
	Result        *solver.Result        `json:"result"`
	Explanation   *explain.Explanation  `json:"explanation,omitempty"`
	RepeatEqual   bool                  `json:"repeat_equal"`
	ExpectMismatch bool                 `json:"expect_mismatch,omitempty"`
	Unlocked      *variantRecord        `json:"unlocked,omitempty"`
	FeatureOff    *variantRecord        `json:"feature_off,omitempty"`
}

type smallResult struct {
	ID            string `json:"id"`
	OK            bool   `json:"ok"`
	DurationMS    int64  `json:"duration_ms"`
	Attempts      int64  `json:"attempts"`
	Backtracks    int64  `json:"backtracks"`
	ConflictTitle string `json:"conflict_title,omitempty"`
}

type diffRecord struct {
	ID       string       `json:"id"`
	Request  solver.Request `json:"request"`
	Diff     *diff.Diff   `json:"diff"`
	Old      *solver.Result `json:"old"`
	New      *solver.Result `json:"new"`
}

type summary struct {
	Seed              int64  `json:"seed"`
	GeneratedAt       string `json:"generated_at"`
	Packages          int    `json:"packages"`
	Versions          int    `json:"versions"`
	DependencyEdges   int    `json:"dependency_edges"`
	Requests          int    `json:"requests"`
	Sat               int    `json:"sat"`
	Unsat             int    `json:"unsat"`
	DeterminismFail  int    `json:"determinism_failures"`
	ExpectMismatches int    `json:"expect_mismatches"`
	ControlFailures   int    `json:"control_failures"`
	GoAssertionErrors []string `json:"go_assertion_errors"`
	TimingMS          timing `json:"timing_ms"`
	TotalSolveMS      int64  `json:"total_solve_ms"`
	TotalAttempts     int64  `json:"total_attempts"`
	TotalBacktracks   int64  `json:"total_backtracks"`
	MaxAttempts       int64  `json:"max_attempts"`
	SmallCases        int    `json:"small_cases"`
	DiffCases         int    `json:"diff_cases"`
}

type timing struct {
	Min int64 `json:"min"`
	P50 int64 `json:"p50"`
	P95 int64 `json:"p95"`
	P99 int64 `json:"p99"`
	Max int64 `json:"max"`
	Avg int64 `json:"avg"`
}

func main() {
	seed := flag.Int64("seed", 20261202, "固定随机种子")
	pkgs := flag.Int("packages", 20000, "大仓库包数量")
	reqs := flag.Int("requests", 2800, "随机请求数量（埋点请求另计）")
	scens := flag.Int("scenarios", 150, "埋点场景数量")
	smallN := flag.Int("small", 60, "小规模穷举用例组数")
	out := flag.String("out", "data/selftest", "工件输出目录")
	flag.Parse()

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fatal(err)
	}

	fmt.Printf("[selftest] 生成大仓库 seed=%d packages=%d scenarios=%d ...\n", *seed, *pkgs, *scens)
	t0 := time.Now()
	big, cases := gen.GenerateBig(gen.Options{
		Seed: *seed, NumPackages: *pkgs, NumRandomRequests: *reqs,
		NumScenarios: *scens, SmallCases: *smallN,
	})
	fmt.Printf("[selftest] 仓库就绪: %d 包, %d 版本, %d 依赖边, %d 请求 (生成耗时 %s)\n",
		big.PackageCount(), big.VersionCount(), big.DependencyCount(), len(cases), time.Since(t0).Round(time.Millisecond))

	writeJSON(filepath.Join(*out, "repo-big.json"), big)
	fmt.Println("[selftest] 已写 repo-big.json")

	fmt.Println("[selftest] 生成元数据更新快照 repo-big-v2.json ...")
	bigV2 := gen.GenerateUpdate(big, *seed+1)
	writeJSON(filepath.Join(*out, "repo-big-v2.json"), bigV2)
	fmt.Printf("[selftest] v2: %d 包, %d 版本\n", bigV2.PackageCount(), bigV2.VersionCount())

	writeJSON(filepath.Join(*out, "requests.json"), map[string]any{
		"seed": *seed,
		"options": map[string]any{"packages": *pkgs, "random_requests": *reqs, "scenarios": *scens},
		"requests": cases,
	})

	// 主求解 + 双跑确定性 + 控制变体。
	records := make([]record, 0, len(cases))
	var durations []int64
	var sumSat, sumUnsat, detFail, expectMis, ctrlFail int
	var totalAttempts, totalBack, maxAttempts int64
	var assertionErrs []string
	tSolve := time.Now()

	for i, cs := range cases {
		r1 := solver.Solve(big, cs.Request)
		r2 := solver.Solve(big, cs.Request)
		c1 := *r1
		c2 := *r2
		c1.Stats.DurationMS = 0
		c2.Stats.DurationMS = 0
		b1, _ := json.Marshal(c1)
		b2, _ := json.Marshal(c2)
		repeatEqual := string(b1) == string(b2)
		if !repeatEqual {
			detFail++
			assertionErrs = append(assertionErrs, fmt.Sprintf("%s 双跑结果不一致", cs.ID))
		}

		ex := explain.Build(r1.Conflict)
		rec := record{
			ID: cs.ID, Tags: cs.Tags, Planted: cs.Planted,
			Result: r1, Explanation: ex, RepeatEqual: repeatEqual,
		}
		durations = append(durations, r1.Stats.DurationMS)
		totalAttempts += r1.Stats.Attempts
		totalBack += r1.Stats.Backtracks
		if r1.Stats.Attempts > maxAttempts {
			maxAttempts = r1.Stats.Attempts
		}
		if r1.OK {
			sumSat++
		} else {
			sumUnsat++
		}

		if cs.Planted != nil && r1.OK != cs.Planted.ExpectOK {
			rec.ExpectMismatch = true
			expectMis++
			assertionErrs = append(assertionErrs, fmt.Sprintf(
				"%s 场景 %s 期望 ok=%v 实际 ok=%v（%s）", cs.ID, cs.Planted.Scenario,
				cs.Planted.ExpectOK, r1.OK, conflictTitle(r1)))
		}

		if cs.Unlocked != nil {
			ur := solver.Solve(big, *cs.Unlocked)
			vr := &variantRecord{OK: ur.OK, DurationMS: ur.Stats.DurationMS,
				Attempts: ur.Stats.Attempts, Backtracks: ur.Stats.Backtracks,
				ConflictTitle: conflictTitle(ur), Explanation: explain.Build(ur.Conflict)}
			rec.Unlocked = vr
			if !ur.OK {
				ctrlFail++
				assertionErrs = append(assertionErrs, fmt.Sprintf("%s 去锁控制变体应可解但失败: %s", cs.ID, conflictTitle(ur)))
			}
		}
		if cs.FeatureOff != nil {
			fr := solver.Solve(big, *cs.FeatureOff)
			vr := &variantRecord{OK: fr.OK, DurationMS: fr.Stats.DurationMS,
				Attempts: fr.Stats.Attempts, Backtracks: fr.Stats.Backtracks,
				ConflictTitle: conflictTitle(fr), Explanation: explain.Build(fr.Conflict)}
			rec.FeatureOff = vr
			if !fr.OK {
				ctrlFail++
				assertionErrs = append(assertionErrs, fmt.Sprintf("%s 关特性控制变体应可解但失败: %s", cs.ID, conflictTitle(fr)))
			}
		}
		records = append(records, rec)
		if (i+1)%500 == 0 {
			fmt.Printf("[selftest] 已求解 %d/%d (sat=%d unsat=%d detFail=%d)\n", i+1, len(cases), sumSat, sumUnsat, detFail)
		}
	}
	writeJSON(filepath.Join(*out, "results.json"), map[string]any{"results": records})
	fmt.Printf("[selftest] 大请求求解完成，求解总耗时 %s；sat=%d unsat=%d\n", time.Since(tSolve).Round(time.Millisecond), sumSat, sumUnsat)

	// 小仓库穷举集。
	fmt.Println("[selftest] 生成小规模穷举用例 ...")
	smallCases := gen.GenerateSmallSuite(*seed+7, *smallN)
	writeJSON(filepath.Join(*out, "small.json"), map[string]any{"cases": smallCases})
	smallRes := make([]smallResult, 0, len(smallCases))
	for _, sc := range smallCases {
		sr := solver.Solve(sc.Repo, sc.Request)
		smallRes = append(smallRes, smallResult{
			ID: sc.ID, OK: sr.OK, DurationMS: sr.Stats.DurationMS,
			Attempts: sr.Stats.Attempts, Backtracks: sr.Stats.Backtracks,
			ConflictTitle: conflictTitle(sr),
		})
	}
	writeJSON(filepath.Join(*out, "small-results.json"), map[string]any{"results": smallRes})
	fmt.Printf("[selftest] 小仓库用例 %d 个已求解（穷举核对交给 verify.py）\n", len(smallCases))

	// 前后对比用例：固定挑选 24 个请求（埋点优先 + 随机）。
	diffCases := pickDiffCases(cases, 24)
	diffRecs := make([]diffRecord, 0, len(diffCases))
	for _, cs := range diffCases {
		oldR := solver.Solve(big, cs.Request)
		newR := solver.Solve(bigV2, cs.Request)
		d := diff.Compare(oldR, newR)
		diffRecs = append(diffRecs, diffRecord{ID: cs.ID, Request: cs.Request, Diff: d, Old: oldR, New: newR})
	}
	writeJSON(filepath.Join(*out, "diff-results.json"), map[string]any{"results": diffRecs})
	fmt.Printf("[selftest] 前后对比用例 %d 个\n", len(diffRecs))

	tm := calcTiming(durations)
	totalMS := int64(0)
	for _, d := range durations {
		totalMS += d
	}
	sum := summary{
		Seed: *seed, GeneratedAt: time.Now().Format(time.RFC3339),
		Packages: big.PackageCount(), Versions: big.VersionCount(),
		DependencyEdges: big.DependencyCount(), Requests: len(cases),
		Sat: sumSat, Unsat: sumUnsat, DeterminismFail: detFail,
		ExpectMismatches: expectMis, ControlFailures: ctrlFail,
		GoAssertionErrors: assertionErrs, TimingMS: tm, TotalSolveMS: totalMS,
		TotalAttempts: totalAttempts, TotalBacktracks: totalBack, MaxAttempts: maxAttempts,
		SmallCases: len(smallCases), DiffCases: len(diffRecs),
	}
	writeJSON(filepath.Join(*out, "summary.json"), sum)

	fmt.Println("\n================ 自测驱动摘要 ================")
	fmt.Printf("仓库: %d 包 / %d 版本 / %d 依赖边\n", sum.Packages, sum.Versions, sum.DependencyEdges)
	fmt.Printf("请求: %d  可解=%d 无解=%d\n", sum.Requests, sum.Sat, sum.Unsat)
	fmt.Printf("耗时(ms) min=%d p50=%d p95=%d p99=%d max=%d avg=%d\n",
		tm.Min, tm.P50, tm.P95, tm.P99, tm.Max, tm.Avg)
	fmt.Printf("尝试总数=%d 退回总数=%d 单请求最大尝试=%d\n", totalAttempts, totalBack, maxAttempts)
	fmt.Printf("确定性失败=%d 埋点预期不符=%d 控制变体失败=%d\n", detFail, expectMis, ctrlFail)
	fmt.Printf("小仓库穷举用例=%d  对比用例=%d\n", len(smallCases), len(diffRecs))
	if len(assertionErrs) > 0 {
		fmt.Println("\n[selftest] Go 侧断言失败：")
		for _, e := range assertionErrs {
			fmt.Println("  - " + e)
		}
		os.Exit(1)
	}
	fmt.Println("[selftest] Go 侧全部断言通过。下一步运行: python3 -I tools/verify.py --dir", *out)
}

func conflictTitle(r *solver.Result) string {
	if r == nil || r.Conflict == nil {
		return ""
	}
	return r.Conflict.Title
}

func calcTiming(ds []int64) timing {
	if len(ds) == 0 {
		return timing{}
	}
	sorted := append([]int64(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum int64
	for _, d := range sorted {
		sum += d
	}
	pct := func(p float64) int64 {
		idx := int(float64(len(sorted)-1) * p)
		return sorted[idx]
	}
	return timing{Min: sorted[0], P50: pct(0.50), P95: pct(0.95), P99: pct(0.99),
		Max: sorted[len(sorted)-1], Avg: sum / int64(len(sorted))}
}

func pickDiffCases(cases []gen.Case, n int) []gen.Case {
	var planted, random []gen.Case
	for _, c := range cases {
		if c.Planted != nil {
			planted = append(planted, c)
		} else {
			random = append(random, c)
		}
	}
	var out []gen.Case
	// 均匀抽取埋点用例。
	step := 1
	if len(planted) > 0 {
		step = len(planted) / (n * 2 / 3)
		if step < 1 {
			step = 1
		}
		for i := 0; i < len(planted) && len(out) < n*2/3; i += step {
			out = append(out, planted[i])
		}
	}
	for i := 0; i < len(random) && len(out) < n; i += 37 {
		out = append(out, random[i])
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func writeJSON(path string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(2)
}

// 确保 repo 包被引用（生成器内部已用，此处保留便于扩展）。
var _ = repo.FormatVersion
