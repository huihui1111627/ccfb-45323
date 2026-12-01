// Package explain 把求解器的结构化冲突树翻译成用户能看懂的中文解释。
package explain

import (
	"fmt"
	"sort"
	"strings"

	"depsolver/internal/solver"
)

// KeyPoint 是一条“凑成矛盾的要求”。
type KeyPoint struct {
	Kind        string   `json:"kind"` // root|lock|dep|conflict|cap|attempt|info
	Text        string   `json:"text"`
	Packages    []string `json:"packages,omitempty"`
	LockName    string   `json:"lock_name,omitempty"`
	LockVersion string   `json:"lock_version,omitempty"`
}

// Explanation 是面向网页/CLI 的失败解释。
type Explanation struct {
	Title       string      `json:"title"`
	Summary     string      `json:"summary"`
	KeyPoints   []KeyPoint  `json:"key_points"`
	Chain       []string    `json:"chain,omitempty"`
	LockName    string      `json:"lock_name,omitempty"`
	LockVersion string      `json:"lock_version,omitempty"`
	Attempts    int         `json:"attempts,omitempty"`
	Text        string      `json:"text"`
}

// Build 根据冲突树与原始请求构造解释；c 为 nil 时返回 nil。
func Build(c *solver.Conflict) *Explanation {
	if c == nil {
		return nil
	}
	path := bestPath(c)

	// 收集路径上所有原因（去重，锁定优先）。
	var reasons []solver.Reason
	seen := map[string]bool{}
	for _, node := range path {
		for _, r := range node.Reasons {
			key := reasonKey(r)
			if seen[key] {
				continue
			}
			seen[key] = true
			reasons = append(reasons, r)
		}
	}
	sort.SliceStable(reasons, func(i, j int) bool {
		if reasons[i].Locked != reasons[j].Locked {
			return reasons[i].Locked
		}
		return reasons[i].Text < reasons[j].Text
	})

	ex := &Explanation{Title: c.Title}
	var lockName, lockVer, target string
	longestChain := 0
	for _, r := range reasons {
		kp := KeyPoint{Kind: r.Kind, Text: r.Text}
		pkgs := []string{}
		if r.Package != "" {
			pkgs = append(pkgs, r.Package)
		}
		if r.Target != "" && r.Target != r.Package {
			pkgs = append(pkgs, r.Target)
		}
		if r.SourcePkg != "" && r.SourcePkg != r.Package && r.SourcePkg != r.Target {
			pkgs = append(pkgs, r.SourcePkg)
		}
		kp.Packages = uniqueSorted(pkgs)
		if r.Locked {
			kp.LockName = firstNonEmpty(r.Package, r.Target)
			kp.LockVersion = strings.TrimPrefix(r.Range, "=")
			lockName = kp.LockName
			lockVer = kp.LockVersion
		}
		if r.Target != "" && target == "" {
			target = r.Target
		}
		if len(r.Trace) > longestChain {
			ex.Chain = append([]string(nil), r.Trace...)
			longestChain = len(r.Trace)
		}
		ex.KeyPoints = append(ex.KeyPoints, kp)
	}

	// 分支尝试概况（根节点是“所有候选都失败”时）。
	if c.Kind == "all-candidates-failed" || c.Kind == "all-cap-offers-failed" {
		ex.Attempts = len(c.Branches)
		ex.KeyPoints = append(ex.KeyPoints, KeyPoint{
			Kind: "attempt",
			Text: fmt.Sprintf("求解器逐一尝试了 %d 个候选（版本或能力提供方），每个候选都在传播约束时产生矛盾并退回", len(c.Branches)),
		})
		for _, b := range c.Branches {
			if b.Conflict != nil {
				ex.KeyPoints = append(ex.KeyPoints, KeyPoint{
					Kind: "attempt",
					Text: fmt.Sprintf("尝试 %s → %s", b.Candidate, b.Conflict.Title),
				})
			}
		}
	}

	ex.LockName, ex.LockVersion = lockName, lockVer
	ex.Summary = buildSummary(c, lockName, lockVer, target, len(reasons))
	ex.Text = renderText(ex)
	return ex
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func uniqueSorted(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func reasonKey(r solver.Reason) string {
	return r.Kind + "|" + r.Source + "|" + r.Target + "|" + r.Range + "|" + r.Cap
}

// bestPath 选择信息量最大的一条根→叶冲突路径（优先含锁定、原因多、更深）。
func bestPath(c *solver.Conflict) []*solver.Conflict {
	if c == nil {
		return nil
	}
	if len(c.Branches) == 0 {
		return []*solver.Conflict{c}
	}
	var bestSub []*solver.Conflict
	bestScore := -1 << 30
	for _, b := range c.Branches {
		if b.Conflict == nil {
			continue
		}
		sub := bestPath(b.Conflict)
		score := pathScore(sub)
		if score > bestScore {
			bestScore = score
			bestSub = sub
		}
	}
	if bestSub == nil {
		return []*solver.Conflict{c}
	}
	return append([]*solver.Conflict{c}, bestSub...)
}

func pathScore(path []*solver.Conflict) int {
	score := 0
	seen := map[string]bool{}
	lock := 0
	for _, n := range path {
		score += len(n.Reasons) * 10
		score += len(n.Branches)
		for _, r := range n.Reasons {
			k := reasonKey(r)
			if !seen[k] {
				seen[k] = true
				score += 5
			}
			if r.Locked {
				lock++
			}
		}
	}
	score += lock * 1000 // 锁定矛盾最需要被指出
	score += len(path) * 2
	return score
}

func buildSummary(c *solver.Conflict, lockName, lockVer, target string, nReasons int) string {
	switch {
	case lockName != "":
		return fmt.Sprintf(
			"无解的直接原因是用户锁定了 %s@%s：该版本是硬约束，求解器不会改动它；"+
				"而请求中的其他依赖要求（见下方第 %d 条起）要求 %s 处于另一个互不相交的版本范围。"+
				"请解除或放宽对 %s 的锁定，或调整造成冲突的版本范围后重试。",
			lockName, lockVer, 1, firstNonEmpty(target, lockName), lockName)
	case c.Kind == "cap-no-offer":
		return fmt.Sprintf("能力「%s」在给定版本范围下没有任何包可以提供：仓库中没有匹配的 provides 声明（或其能力版本都不在范围内）。", c.Target)
	case c.Kind == "lock-unknown":
		return fmt.Sprintf("锁定的包 %s 不在仓库元数据中，无法满足锁定要求。", c.LockName)
	case c.Kind == "lock-version-missing":
		return fmt.Sprintf("锁定的版本 %s@%s 不存在于仓库中。", c.LockName, c.LockVer)
	case target != "" && nReasons > 0:
		return fmt.Sprintf("包 %s 被 %d 条要求同时约束，这些要求允许的版本集合没有交集，"+
			"因此不存在一组互相兼容的版本。下面列出凑成矛盾的具体要求及其来源。", target, nReasons)
	case c.Title != "":
		return c.Title + "。求解器已穷举所有候选组合，均不满足全部约束。"
	default:
		return "不存在满足全部约束的版本组合；求解器已穷举所有候选。"
	}
}

func renderText(ex *Explanation) string {
	var b strings.Builder
	b.WriteString("求解失败：" + ex.Title + "\n")
	b.WriteString(ex.Summary + "\n\n")
	b.WriteString("冲突要求：\n")
	for i, kp := range ex.KeyPoints {
		if kp.Kind == "attempt" {
			b.WriteString(fmt.Sprintf("  · %s\n", kp.Text))
			continue
		}
		tag := ""
		if kp.Kind == "lock" {
			tag = "[锁定] "
		} else if kp.Kind == "conflict" {
			tag = "[冲突声明] "
		} else if kp.Kind == "root" {
			tag = "[用户请求] "
		}
		b.WriteString(fmt.Sprintf("  %d. %s%s\n", i+1, tag, kp.Text))
	}
	if len(ex.Chain) > 0 {
		b.WriteString("\n依赖链：\n")
		for _, s := range ex.Chain {
			b.WriteString("  → " + s + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
