// Package solver 实现包依赖约束求解器。
//
// 求解模型：
//   - 每个真实包是一个变量，域是该包的全部版本（按语义版本升序编号）。
//   - 根请求范围与用户锁定构成初始域约束。
//   - 每个被选中的版本会激活其依赖/冲突声明，对目标变量的域做交集收窄
//     （依赖：只保留满足范围的版本；冲突：剔除满足冲突范围的版本）。
//   - 可选依赖仅在请求启用对应特性时激活。
//   - 能力（provides）需求是一个析取选择：从所有报价 (提供包, 版本) 中
//     选一个落为真实包版本；同一真实包始终只有一个版本。
//   - 传播（单点域自动赋值）+ MRV 分支 + 完备回溯；每次失败保留结构化
//     冲突树，供 explain 生成人话解释。
//
// 求解是完备的：分支覆盖每个变量域的全部候选与每个能力需求的全部报价，
// 因此返回无解时确实不存在可行版本组合。排序全部显式确定，相同输入
// 必然得到相同结果。
package solver

import (
	"fmt"
	"math/bits"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"depsolver/internal/repo"
	"depsolver/internal/semver"
)

// Request 是一次安装请求。
type Request struct {
	Roots    []RootReq         `json:"roots"`
	Features []string          `json:"features,omitempty"`
	Locks    map[string]string `json:"locks,omitempty"`
}

// RootReq 是一个根包要求。
type RootReq struct {
	Name  string `json:"name"`
	Range string `json:"range"`
}

// Stats 记录求解过程统计（用于网页展示“尝试/退回”次数）。
type Stats struct {
	Attempts     int64 `json:"attempts"`      // 尝试的候选版本/报价次数
	Backtracks   int64 `json:"backtracks"`    // 回退次数（候选失败并撤销）
	Decisions    int64 `json:"decisions"`     // 决策点数量
	Propagations int64 `json:"propagations"`  // 传播轮数
	SearchNodes  int64 `json:"search_nodes"`  // 搜索节点数
	Variables    int   `json:"variables"`     // 最终涉及的包变量数
	Constraints  int   `json:"constraints"`   // 生效的依赖/冲突声明数
	DurationMS   int64 `json:"duration_ms"`   // 求解耗时（毫秒）
}

// Reason 描述一条导致版本被排除或构成矛盾的要求。
type Reason struct {
	Kind      string   `json:"kind"` // root|lock|dep|conflict|cap|meta
	Text      string   `json:"text"`
	Source    string   `json:"source,omitempty"`     // 发起约束的 包@版本
	SourcePkg string   `json:"source_pkg,omitempty"` // 发起约束的包名
	Target    string   `json:"target,omitempty"`     // 被约束的目标名
	Range     string   `json:"range,omitempty"`      // 约束范围原文
	Package   string   `json:"package,omitempty"`    // 相关包名
	Cap       string   `json:"cap,omitempty"`        // 相关能力名
	Locked    bool     `json:"locked,omitempty"`     // 是否来自用户锁定
	Trace     []string `json:"trace,omitempty"`      // 从根到该约束的依赖链
}

// BranchConflict 是一个分支候选失败时的子冲突。
type BranchConflict struct {
	Candidate string    `json:"candidate"`
	Conflict  *Conflict `json:"conflict"`
}

// Conflict 是结构化冲突（冲突树节点）。
type Conflict struct {
	Kind      string           `json:"kind"`
	Title     string           `json:"title"`
	Target    string           `json:"target,omitempty"`
	Reasons   []Reason         `json:"reasons,omitempty"`
	Branches  []BranchConflict `json:"branches,omitempty"`
	LockName  string           `json:"lock_name,omitempty"`
	LockVer   string           `json:"lock_version,omitempty"`
	Candidate string          `json:"candidate,omitempty"`
}

// Selected 是解中的一个包。
type Selected struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	VIdx    int    `json:"v_index"`
	Role    string `json:"role"`              // root|locked|cap-provider|dependency
	CapFor  string `json:"cap_for,omitempty"` // 该包版本提供并被选中的能力
}

// Edge 是依赖图中的一条边。
type Edge struct {
	From       string `json:"from"`
	To         string `json:"to"`
	FromVer    string `json:"from_version"`
	ToVer      string `json:"to_version"`
	Kind       string `json:"kind"` // dep|cap-dep|conflict
	Range      string `json:"range,omitempty"`
	Feature    string `json:"feature,omitempty"`
	Capability string `json:"capability,omitempty"`
	ConflictOK bool   `json:"conflict_ok,omitempty"`
}

// Solution 是一组互相兼容的版本选择与依赖图边。
type Solution struct {
	Packages []Selected `json:"packages"`
	Edges    []Edge     `json:"edges"`
}

// Result 是 Solve 的完整结果。
type Result struct {
	OK       bool       `json:"ok"`
	Request  Request    `json:"request"`
	Solution *Solution  `json:"solution,omitempty"`
	Conflict *Conflict  `json:"conflict,omitempty"`
	Stats    Stats      `json:"stats"`
}

// ---------- 追踪（临时诊断） ----------

var traceEnabled bool

func tracef(format string, args ...any) {
	if traceEnabled {
		fmt.Fprintf(os.Stderr, "TRACE "+format+"\n", args...)
	}
}

func traceConflict(c *Conflict, indent string) {
	if c == nil {
		return
	}
	tracef("%sCONFLICT kind=%s title=%s target=%s", indent, c.Kind, c.Title, c.Target)
	for i, r := range c.Reasons {
		if i >= 6 {
			tracef("%s  reason... (%d total)", indent, len(c.Reasons))
			break
		}
		tracef("%s  REASON [%s locked=%v] %s", indent, r.Kind, r.Locked, r.Text)
	}
	if len(c.Branches) > 0 {
		b := c.Branches[0]
		tracef("%s  first branch candidate=%s", indent, b.Candidate)
		traceConflict(b.Conflict, indent+"    ")
	}
}

// ---------- 位集域 ----------

type bitset struct {
	words []uint64
	n     int
}

func newBitset(n int) *bitset {
	w := (n + 63) / 64
	b := &bitset{words: make([]uint64, w), n: n}
	for i := range b.words {
		b.words[i] = ^uint64(0)
	}
	if n%64 != 0 {
		b.words[w-1] = (uint64(1) << uint(n%64)) - 1
	}
	return b
}

func (b *bitset) has(i int) bool {
	return b.words[i/64]&(uint64(1)<<uint(i%64)) != 0
}

func (b *bitset) count() int {
	n := 0
	for _, w := range b.words {
		n += bits.OnesCount64(w)
	}
	return n
}

func (b *bitset) sole() (int, bool) {
	if b.count() != 1 {
		return -1, false
	}
	for wi, w := range b.words {
		if w != 0 {
			bi := bits.TrailingZeros64(w)
			return wi*64 + bi, true
		}
	}
	return -1, false
}

// indicesDesc 返回置位下标，按从大到小（版本从新到旧）。
func (b *bitset) indicesDesc() []int {
	var out []int
	for wi := len(b.words) - 1; wi >= 0; wi-- {
		w := b.words[wi]
		for w != 0 {
			bi := bits.Len64(w) - 1
			idx := wi*64 + bi
			if idx < b.n {
				out = append(out, idx)
			}
			w &^= uint64(1) << uint(bi)
		}
	}
	return out
}

// ---------- 撤销日志 ----------

const (
	uAssign = iota
	uMask
	uCapAdd
	uVar
	uDeferred
	uRequire
)

type elimChange struct {
	idx int
	r   Reason
}

type undoEntry struct {
	kind     int
	pkg      string
	oldWords []uint64
	elim     []elimChange
	capID    int
	reqOld   bool
}

// deferredClause 是一条针对“尚未成为需求变量”的目标的冲突条款，
// 等目标域被依赖/根/锁/能力选择引入时再施加。
type deferredClause struct {
	rng    semver.Range
	reason Reason
}

// ---------- 能力需求 ----------

type capDemand struct {
	id        int
	cap       string
	rng       semver.Range
	rawRange  string
	sourcePkg string
	sourceVer string
	reason    Reason
	offers    []repo.ProviderOffer // 已按范围过滤、按确定性顺序排列
	chosen    *repo.ProviderOffer
}

// ---------- 求解引擎 ----------

type engine struct {
	repo *repo.Repo
	req  Request
	feat map[string]bool

	assigned map[string]int
	domains  map[string]*bitset
	elim     map[string][]Reason
	chain    map[string][]string
	intro    map[string]Reason
	required map[string]bool // 由根/锁/真实依赖引入的必装包；能力候选提供方不在此列
	// varOrder 是 domains 中所有变量名的有序切片（字典序），新建变量时有序插入、
	// uVar 回滚时删除；使传播/MRV 扫描保持确定性且避免每次重新排序。
	varOrder    []string
	lockReasons map[string]Reason // 包名 -> 用户锁定原因（setup 阶段建立）
	deferred    map[string][]deferredClause // 目标名 -> 延迟冲突条款

	log        []undoEntry
	queue      []string
	capDemands []*capDemand
	nextCapID  int

	maxAttempts int64 // 0 表示不限制（调试/安全闸）

	stats           Stats
	constraintCount int
}

// Solve 对仓库 repo 求解请求 req，永远返回非 nil 的 *Result。
func Solve(r *repo.Repo, req Request) *Result {
	if os.Getenv("DEPSOLVER_TRACE") != "" {
		traceEnabled = true
	}
	start := time.Now()
	e := &engine{
		repo:        r,
		req:         req,
		feat:        make(map[string]bool),
		assigned:    make(map[string]int),
		domains:     make(map[string]*bitset),
		elim:        make(map[string][]Reason),
		chain:       make(map[string][]string),
		intro:       make(map[string]Reason),
		required:    make(map[string]bool),
		lockReasons: make(map[string]Reason),
		deferred:    make(map[string][]deferredClause),
	}
	for _, f := range req.Features {
		e.feat[f] = true
	}
	if v := os.Getenv("DEPSOLVER_MAX_ATTEMPTS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			e.maxAttempts = n
		}
	}

	res := &Result{Request: req}
	if c := e.setup(); c != nil {
		e.stats.DurationMS = time.Since(start).Milliseconds()
		res.Conflict = c
		res.Stats = e.stats
		return res
	}
	c := e.search()
	e.stats.DurationMS = time.Since(start).Milliseconds()
	e.stats.Variables = len(e.assigned)
	e.stats.Constraints = e.constraintCount
	res.Stats = e.stats
	if c != nil {
		res.Conflict = c
		return res
	}
	res.OK = true
	res.Solution = e.buildSolution()
	return res
}

// setup 应用根请求与锁定。
func (e *engine) setup() *Conflict {
	// 1) 锁定：硬约束，先落地。
	lockNames := make([]string, 0, len(e.req.Locks))
	for n := range e.req.Locks {
		lockNames = append(lockNames, n)
	}
	sort.Strings(lockNames)
	for _, name := range lockNames {
		raw := e.req.Locks[name]
		p, ok := e.repo.PkgByName[name]
		if !ok {
			return &Conflict{
				Kind:     "lock-unknown",
				Title:    fmt.Sprintf("锁定失败：被锁定的包 %s 不在仓库元数据中", name),
				Target:   name,
				LockName: name,
				Reasons: []Reason{{
					Kind: "lock", Locked: true, Package: name,
					Text: fmt.Sprintf("用户要求锁定 %s=%s，但仓库中不存在包 %s", name, raw, name),
				}},
			}
		}
		idx, ok := e.repo.FindVersionIndex(name, raw)
		if !ok {
			return &Conflict{
				Kind:     "lock-version-missing",
				Title:    fmt.Sprintf("锁定失败：包 %s 没有版本 %s", name, raw),
				Target:   name,
				LockName: name, LockVer: raw,
				Reasons: []Reason{{
					Kind: "lock", Locked: true, Package: name,
					Text: fmt.Sprintf("用户锁定 %s 到 %s，但 %s 的可用版本为 %s",
						name, raw, name, versionList(p)),
				}},
			}
		}
		r := Reason{
			Kind: "lock", Locked: true, Package: name, Target: name,
			Range: "=" + raw,
			Text:  fmt.Sprintf("用户锁定 %s 必须使用版本 %s（求解过程中绝不改变）", name, raw),
		}
		e.lockReasons[name] = r
		if c := e.restrict(name, func(i int) bool { return i == idx }, r); c != nil {
			c.LockName = name
			c.LockVer = raw
			return e.withLocks(c)
		}
	}

	// 2) 根请求。
	for _, root := range e.req.Roots {
		rng, err := semver.ParseRange(root.Range)
		if err != nil {
			return &Conflict{
				Kind:   "bad-request",
				Title:  fmt.Sprintf("请求的版本范围无法解析：%s %s", root.Name, root.Range),
				Target: root.Name,
				Reasons: []Reason{{Kind: "meta", Text: err.Error(), Package: root.Name}},
			}
		}
		r := Reason{
			Kind: "root", Package: root.Name, Target: root.Name, Range: root.Range,
			Text: fmt.Sprintf("用户请求安装 %s（版本要求 %s）", root.Name, root.Range),
		}
		if e.repo.IsPackage(root.Name) {
			target := root.Name
			if c := e.restrict(target, func(i int) bool { return rng.Match(e.repo.Sorted[target][i].Sem) }, r); c != nil {
				return c
			}
			continue
		}
		if offers, ok := e.repo.Providers[root.Name]; ok {
			var feas []repo.ProviderOffer
			for _, o := range offers {
				if rng.Match(o.CapSem) {
					feas = append(feas, o)
				}
			}
			if len(feas) == 0 {
				return e.capNoOfferConflict(root.Name, root.Range, r, offers)
			}
			e.addCapDemand(root.Name, rng, root.Range, "", "", r, feas)
			continue
		}
		return &Conflict{
			Kind:   "unknown-package",
			Title:  fmt.Sprintf("请求的包或能力 %s 在仓库中不存在", root.Name),
			Target: root.Name,
			Reasons: []Reason{{
				Kind: "meta", Package: root.Name,
				Text: fmt.Sprintf("仓库中没有名为 %s 的包，也没有任何包提供同名能力", root.Name),
			}},
		}
	}
	return nil
}

func versionList(p *repo.Package) string {
	vs := make([]string, 0, len(p.Versions))
	for _, v := range p.Versions {
		vs = append(vs, v.Version)
	}
	sort.Strings(vs)
	if len(vs) > 12 {
		return fmt.Sprintf("%s 等 %d 个版本", vs[:12], len(vs))
	}
	return fmt.Sprintf("%v", vs)
}

// ---------- 域操作 ----------

// ensureVar 确保包变量存在；新建域会记入撤销日志（失败回滚时删除，
// 避免失败分支产生的孤儿变量被当成必装包）。
func (e *engine) ensureVar(pkg string) *bitset {
	if d, ok := e.domains[pkg]; ok {
		return d
	}
	n := len(e.repo.Sorted[pkg])
	d := newBitset(n)
	e.domains[pkg] = d
	e.elim[pkg] = make([]Reason, n)
	// 有序插入 varOrder。
	idx := sort.SearchStrings(e.varOrder, pkg)
	e.varOrder = append(e.varOrder, "")
	copy(e.varOrder[idx+1:], e.varOrder[idx:])
	e.varOrder[idx] = pkg
	e.log = append(e.log, undoEntry{kind: uVar, pkg: pkg})
	return d
}

func (e *engine) removeVarOrder(pkg string) {
	idx := sort.SearchStrings(e.varOrder, pkg)
	if idx < len(e.varOrder) && e.varOrder[idx] == pkg {
		e.varOrder = append(e.varOrder[:idx], e.varOrder[idx+1:]...)
	}
}

// addDeferredConflict 登记一条针对尚未引入变量的冲突条款。
func (e *engine) addDeferredConflict(target string, rng semver.Range, r Reason) {
	e.deferred[target] = append(e.deferred[target], deferredClause{rng: rng, reason: r})
	e.log = append(e.log, undoEntry{kind: uDeferred, pkg: target})
}

// touchVar 确保变量存在，并在其首次创建时施加此前登记的延迟冲突条款。
func (e *engine) touchVar(pkg string) (*bitset, *Conflict) {
	_, existed := e.domains[pkg]
	d := e.ensureVar(pkg)
	if !existed {
		for _, cl := range e.deferred[pkg] {
			rng := cl.rng
			c := e.applyMask(pkg, func(i int) bool {
				return !rng.Match(e.repo.Sorted[pkg][i].Sem)
			}, cl.reason)
			if c != nil {
				return d, c
			}
		}
	}
	return d, nil
}

// restrict 用“允许谓词”收窄 pkg 的域，并记录每个被新排除候选的决定性原因。
// 只有需求类约束（根/锁/依赖/能力）才应调用本方法；冲突在目标变量
// 尚不存在时走 addDeferredConflict，避免冲突声明凭空引入必装变量。
func (e *engine) restrict(pkg string, allow func(int) bool, r Reason) *Conflict {
	_, existed := e.domains[pkg]
	d, c := e.touchVar(pkg)
	if c != nil {
		return c
	}
	if !existed {
		e.intro[pkg] = r
	}
	// restrict 只用于根/锁/真实依赖等需求约束 => 该包是必装变量。
	if !e.required[pkg] {
		e.log = append(e.log, undoEntry{kind: uRequire, pkg: pkg, reqOld: false})
		e.required[pkg] = true
	}
	return e.applyMask(pkg, allow, r, d)
}

// applyMask 对已存在的域施加允许谓词收窄。
func (e *engine) applyMask(pkg string, allow func(int) bool, r Reason, d ...*bitset) *Conflict {
	var dom *bitset
	if len(d) > 0 {
		dom = d[0]
	} else {
		dom = e.domains[pkg]
	}
	n := len(e.repo.Sorted[pkg])
	oldWords := append([]uint64(nil), dom.words...)
	newWords := make([]uint64, len(dom.words))
	var elimChanges []elimChange
	changed := false
	for w := 0; w < len(dom.words); w++ {
		var mask uint64
		base := w * 64
		for b := 0; b < 64; b++ {
			idx := base + b
			if idx >= n {
				break
			}
			if allow(idx) {
				mask |= uint64(1) << uint(b)
			}
		}
		nw := dom.words[w] & mask
		if nw != dom.words[w] {
			changed = true
		}
		lost := dom.words[w] &^ nw
		for lost != 0 {
			bi := bits.TrailingZeros64(lost)
			idx := w*64 + bi
			if e.elim[pkg][idx].Kind == "" {
				e.elim[pkg][idx] = r
				elimChanges = append(elimChanges, elimChange{idx: idx, r: r})
			}
			lost &^= uint64(1) << uint(bi)
		}
		newWords[w] = nw
	}
	if !changed {
		return nil
	}
	e.log = append(e.log, undoEntry{kind: uMask, pkg: pkg, oldWords: oldWords, elim: elimChanges})
	dom.words = newWords

	if dom.count() == 0 {
		return e.emptyDomainConflict(pkg)
	}
	if ai, ok := e.assigned[pkg]; ok && !dom.has(ai) {
		return e.assignedExcludedConflict(pkg, ai)
	}
	return nil
}

func (e *engine) snapshot() int { return len(e.log) }

func (e *engine) undoTo(snap int) {
	for len(e.log) > snap {
		en := e.log[len(e.log)-1]
		e.log = e.log[:len(e.log)-1]
		switch en.kind {
		case uAssign:
			delete(e.assigned, en.pkg)
			delete(e.chain, en.pkg)
		case uMask:
			if d, ok := e.domains[en.pkg]; ok {
				d.words = append([]uint64(nil), en.oldWords...)
			}
			for _, ch := range en.elim {
				if el, ok := e.elim[en.pkg]; ok && ch.idx < len(el) {
					el[ch.idx] = Reason{}
				}
			}
		case uCapAdd:
			id := en.capID
			out := e.capDemands[:0]
			for _, d := range e.capDemands {
				if d.id != id {
					out = append(out, d)
				}
			}
			e.capDemands = out
		case uVar:
			delete(e.domains, en.pkg)
			delete(e.elim, en.pkg)
			delete(e.intro, en.pkg)
			delete(e.required, en.pkg)
			e.removeVarOrder(en.pkg)
		case uRequire:
			e.required[en.pkg] = en.reqOld
		case uDeferred:
			sl := e.deferred[en.pkg]
			if len(sl) > 0 {
				e.deferred[en.pkg] = sl[:len(sl)-1]
			}
		}
	}
}

// assign 把 pkg 固定到版本下标 idx（调用方需保证 idx 在当前域内）。
func (e *engine) assign(pkg string, idx int, why Reason) *Conflict {
	if cur, ok := e.assigned[pkg]; ok {
		if cur == idx {
			return nil
		}
		return &Conflict{
			Kind:   "assigned-conflict",
			Title:  fmt.Sprintf("包 %s 已选定 %s，不能再改为 %s", pkg, e.versionLabel(pkg, cur), e.versionLabel(pkg, idx)),
			Target: pkg,
		}
	}
	d, tc := e.touchVar(pkg)
	if tc != nil {
		return tc
	}
	if !d.has(idx) {
		r := e.elim[pkg][idx]
		if r.Kind == "" {
			r = why
		}
		return &Conflict{
			Kind:      "candidate-excluded",
			Title:     fmt.Sprintf("候选版本 %s 不在 %s 的允许域内", e.versionLabel(pkg, idx), pkg),
			Target:    pkg,
			Candidate: e.versionLabel(pkg, idx),
			Reasons:   []Reason{r},
		}
	}
	e.log = append(e.log, undoEntry{kind: uAssign, pkg: pkg})
	e.assigned[pkg] = idx
	if _, exists := e.intro[pkg]; !exists || e.intro[pkg].Kind == "" {
		e.intro[pkg] = why
	}
	e.chain[pkg] = e.buildChain(pkg, idx, why)
	e.queue = append(e.queue, pkg)
	return nil
}

func (e *engine) versionLabel(pkg string, idx int) string {
	vv := e.repo.Sorted[pkg][idx]
	return pkg + "@" + vv.Meta.Version
}

// buildChain 构造从根请求到本次选择的人类可读依赖链（非递归，避免环/冲突原因导致死循环）。
func (e *engine) buildChain(pkg string, idx int, why Reason) []string {
	ver := e.repo.Sorted[pkg][idx].Meta.Version
	switch why.Kind {
	case "root":
		return []string{fmt.Sprintf("用户请求安装 %s（版本要求 %s）", pkg, why.Range)}
	case "lock":
		return []string{fmt.Sprintf("用户锁定 %s@%s", pkg, strings.TrimPrefix(why.Range, "="))}
	case "cap":
		base := e.chain[why.SourcePkg]
		return append(copyStrings(base), fmt.Sprintf(
			"%s 通过能力「%s」（范围 %s）需要一个提供方，选中 %s@%s",
			why.Source, why.Cap, why.Range, pkg, ver))
	case "dep":
		base := e.chain[why.SourcePkg]
		return append(copyStrings(base), fmt.Sprintf(
			"%s 依赖 %s（范围 %s）", why.Source, pkg, why.Range))
	default:
		// conflict/meta/choice 等：原因构造时自带 Trace（含来源链），直接沿用。
		if len(why.Trace) > 0 {
			return append(copyStrings(why.Trace), fmt.Sprintf("→ 选定 %s@%s", pkg, ver))
		}
		if intro, ok := e.intro[pkg]; ok && len(intro.Trace) > 0 {
			return append(copyStrings(intro.Trace), fmt.Sprintf("→ 选定 %s@%s", pkg, ver))
		}
		return []string{fmt.Sprintf("选择 %s@%s", pkg, ver)}
	}
}

func copyStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	out := make([]string, len(s))
	copy(out, s)
	return out
}

// ---------- 冲突构造 ----------

func sortReasons(rs []Reason) {
	sort.SliceStable(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if a.Locked != b.Locked {
			return a.Locked // 锁定原因排最前
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		if a.Range != b.Range {
			return a.Range < b.Range
		}
		return a.Text < b.Text
	})
}

func (e *engine) distinctReasons(pkg string) []Reason {
	seen := make(map[string]bool)
	var out []Reason
	for _, r := range e.elim[pkg] {
		if r.Kind == "" {
			continue
		}
		key := r.Kind + "|" + r.Source + "|" + r.Target + "|" + r.Range + "|" + r.Cap
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	sortReasons(out)
	return out
}

func lockFromReasons(rs []Reason) (name, ver string) {
	for _, r := range rs {
		if r.Locked {
			name = r.Package
			if name == "" {
				name = r.Target
			}
			ver = stringsTrimPrefix(r.Range, "=")
			return
		}
	}
	return
}

func stringsTrimPrefix(s, prefix string) string {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):]
	}
	return s
}

// withLocks 检查冲突是否涉及某个用户锁定的包（冲突目标是锁定包，或矛盾原因
// 来自锁定包的已选版本），若是则把锁定原因注入冲突并标注 LockName，
// 保证“锁定导致无解”的解释能明确指出是哪一个锁定。
func (e *engine) withLocks(c *Conflict) *Conflict {
	if c == nil || len(e.lockReasons) == 0 {
		return c
	}
	implicated := map[string]bool{}
	if c.Target != "" {
		if _, ok := e.lockReasons[c.Target]; ok {
			implicated[c.Target] = true
		}
	}
	for _, r := range c.Reasons {
		if r.Locked {
			n := firstNonEmptyReason(r.Package, r.Target)
			if n != "" {
				implicated[n] = true
			}
		}
		if r.SourcePkg != "" {
			if _, ok := e.lockReasons[r.SourcePkg]; ok {
				implicated[r.SourcePkg] = true
			}
		}
		if r.Package != "" {
			if _, ok := e.lockReasons[r.Package]; ok {
				implicated[r.Package] = true
			}
		}
	}
	if len(implicated) == 0 {
		return c
	}
	names := make([]string, 0, len(implicated))
	for n := range implicated {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		lr := e.lockReasons[n]
		c.Reasons = append(c.Reasons, lr)
		if c.LockName == "" {
			c.LockName = n
			c.LockVer = stringsTrimPrefix(lr.Range, "=")
		}
	}
	sortReasons(c.Reasons)
	return c
}

func firstNonEmptyReason(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func (e *engine) emptyDomainConflict(pkg string) *Conflict {
	rs := e.distinctReasons(pkg)
	c := &Conflict{
		Kind:    "empty-domain",
		Target:  pkg,
		Title:   fmt.Sprintf("包 %s 的全部 %d 个版本都被至少一条要求排除，没有可行版本", pkg, len(e.repo.Sorted[pkg])),
		Reasons: rs,
	}
	if n, v := lockFromReasons(rs); n != "" {
		c.LockName, c.LockVer = n, v
		c.Title = fmt.Sprintf("锁定 %s@%s 与其他要求在包 %s 上的版本范围互不兼容", n, v, pkg)
	}
	return e.withLocks(c)
}

func (e *engine) assignedExcludedConflict(pkg string, idx int) *Conflict {
	rs := e.distinctReasons(pkg)
	c := &Conflict{
		Kind:      "assigned-excluded",
		Target:    pkg,
		Candidate: e.versionLabel(pkg, idx),
		Title:     fmt.Sprintf("已选定的 %s 被后续约束排除", e.versionLabel(pkg, idx)),
		Reasons:   rs,
	}
	if n, v := lockFromReasons(rs); n != "" {
		c.LockName, c.LockVer = n, v
	}
	return e.withLocks(c)
}

func (e *engine) capNoOfferConflict(capName, rawRange string, r Reason, allOffers []repo.ProviderOffer) *Conflict {
	rs := []Reason{r}
	for _, o := range allOffers {
		ver := ""
		if o.VIdx >= 0 && o.VIdx < len(e.repo.Sorted[o.Pkg]) {
			ver = e.repo.Sorted[o.Pkg][o.VIdx].Meta.Version
		}
		rs = append(rs, Reason{
			Kind: "cap", Cap: capName, Package: o.Pkg,
			Text: fmt.Sprintf("能力「%s」的提供方 %s@%s 的能力版本 %s 不满足范围 %s",
				capName, o.Pkg, ver, o.CapRaw, rawRange),
		})
	}
	return e.withLocks(&Conflict{
		Kind:   "cap-no-offer",
		Target: capName,
		Title:  fmt.Sprintf("能力「%s」在范围 %s 下没有任何可用提供方", capName, rawRange),
		Reasons: rs,
	})
}

func (e *engine) capDeadConflict(d *capDemand) *Conflict {
	rs := []Reason{d.reason}
	// 逐个报价给出当前不可选的决定性原因。
	for _, o := range d.offers {
		label := fmt.Sprintf("%s@%s（提供能力版本 %s）", o.Pkg, e.repo.Sorted[o.Pkg][o.VIdx].Meta.Version, o.CapRaw)
		if cur, ok := e.assigned[o.Pkg]; ok {
			if cur != o.VIdx {
				rs = append(rs, Reason{
					Kind: "cap", Cap: d.cap, Package: o.Pkg,
					Text: fmt.Sprintf("候选提供方 %s 不可选：包 %s 已被选定为 %s",
						label, o.Pkg, e.versionLabel(o.Pkg, cur)),
				})
				continue
			}
		}
		d0 := e.ensureVar(o.Pkg)
		if !d0.has(o.VIdx) {
			dec := e.elim[o.Pkg][o.VIdx]
			txt := "其版本已被其他约束排除"
			if dec.Kind != "" {
				txt = dec.Text
			}
			rs = append(rs, Reason{
				Kind: "cap", Cap: d.cap, Package: o.Pkg,
				Text: fmt.Sprintf("候选提供方 %s 不可选：%s", label, txt),
			})
		}
	}
	c := &Conflict{
		Kind:   "cap-no-feasible",
		Target: d.cap,
		Title:  fmt.Sprintf("能力「%s」的所有候选提供方在当前约束下都不可选", d.cap),
		Reasons: rs,
	}
	if n, v := lockFromReasons(rs); n != "" {
		c.LockName, c.LockVer = n, v
	}
	return e.withLocks(c)
}

func (e *engine) unknownTargetConflict(name string, r Reason) *Conflict {
	return &Conflict{
		Kind:    "unknown-target",
		Target:  name,
		Title:   fmt.Sprintf("依赖目标 %s 在仓库中既不是包也没有能力提供方", name),
		Reasons: []Reason{r},
	}
}

// ---------- 能力需求 ----------

func (e *engine) addCapDemand(capName string, rng semver.Range, rawRange, srcPkg, srcVer string, r Reason, offers []repo.ProviderOffer) {
	e.nextCapID++
	e.capDemands = append(e.capDemands, &capDemand{
		id: e.nextCapID, cap: capName, rng: rng, rawRange: rawRange,
		sourcePkg: srcPkg, sourceVer: srcVer, reason: r, offers: offers,
	})
	e.log = append(e.log, undoEntry{kind: uCapAdd, capID: e.nextCapID})
}

func (e *engine) capSatisfied(d *capDemand) bool {
	for i := range d.offers {
		o := d.offers[i]
		if ai, ok := e.assigned[o.Pkg]; ok && ai == o.VIdx {
			o2 := o
			d.chosen = &o2
			return true
		}
	}
	return false
}

// feasibleOffers 返回在当前域/赋值状态下仍可选择的报价，保持确定性顺序。
func (e *engine) feasibleOffers(d *capDemand) ([]repo.ProviderOffer, *Conflict) {
	var out []repo.ProviderOffer
	for _, o := range d.offers {
		if ai, ok := e.assigned[o.Pkg]; ok {
			if ai == o.VIdx {
				out = append(out, o)
			}
			continue
		}
		d0, tc := e.touchVar(o.Pkg)
		if tc != nil {
			return nil, tc
		}
		if d0.has(o.VIdx) {
			out = append(out, o)
		}
	}
	return out, nil
}

// ---------- 传播 ----------

func (e *engine) propagate() *Conflict {
	for {
		e.stats.Propagations++
		progressed := false

		for len(e.queue) > 0 {
			pkg := e.queue[0]
			e.queue = e.queue[1:]
			if _, ok := e.assigned[pkg]; !ok {
				continue
			}
			if c := e.applyOutgoing(pkg); c != nil {
				return c
			}
			progressed = true
		}

		names := e.varOrder // 已按字典序维护，无需每次排序
		for _, pkg := range names {
			d := e.domains[pkg]
			if d.count() == 0 {
				return e.emptyDomainConflict(pkg)
			}
			if idx, ok := e.assigned[pkg]; ok {
				if !d.has(idx) {
					return e.assignedExcludedConflict(pkg, idx)
				}
				continue
			}
			if sole, ok := d.sole(); ok {
				why := e.intro[pkg]
				if c := e.assign(pkg, sole, why); c != nil {
					return c
				}
				progressed = true
			}
		}
		if !progressed {
			return nil
		}
	}
}

// applyOutgoing 处理一个已选版本的全部激活依赖与冲突声明。
func (e *engine) applyOutgoing(pkg string) *Conflict {
	idx := e.assigned[pkg]
	vv := e.repo.Sorted[pkg][idx]
	vm := vv.Meta
	srcLabel := pkg + "@" + vm.Version
	trace := append(copyStrings(e.chain[pkg]), srcLabel)

	for i := range vm.Dependencies {
		d := &vm.Dependencies[i]
		if d.Feature != "" && !e.feat[d.Feature] {
			continue // 特性未启用：可选依赖不生效
		}
		rng, err := semver.ParseRange(d.Range)
		if err != nil {
			return &Conflict{Kind: "meta", Title: "元数据中的版本范围非法: " + d.Range, Reasons: []Reason{{Kind: "meta", Text: err.Error()}}}
		}
		r := Reason{
			Kind: "dep", Text: fmt.Sprintf("%s 依赖 %s %s", srcLabel, d.Name, d.Range),
			Source: srcLabel, SourcePkg: pkg, Target: d.Name, Range: d.Range,
			Package: d.Name, Trace: trace,
		}
		if e.repo.IsPackage(d.Name) {
			target := d.Name
			r2 := rng
			if c := e.restrict(target, func(i int) bool {
				return r2.Match(e.repo.Sorted[target][i].Sem)
			}, r); c != nil {
				return c
			}
			continue
		}
		if offers, ok := e.repo.Providers[d.Name]; ok {
			var feas []repo.ProviderOffer
			for _, o := range offers {
				if rng.Match(o.CapSem) {
					feas = append(feas, o)
				}
			}
			if len(feas) == 0 {
				return e.capNoOfferConflict(d.Name, d.Range, r, offers)
			}
			e.addCapDemand(d.Name, rng, d.Range, pkg, vm.Version, r, feas)
			continue
		}
		return e.unknownTargetConflict(d.Name, r)
	}

	for i := range vm.Conflicts {
		cf := &vm.Conflicts[i]
		rng, err := semver.ParseRange(cf.Range)
		if err != nil {
			return &Conflict{Kind: "meta", Title: "元数据中的冲突范围非法: " + cf.Range, Reasons: []Reason{{Kind: "meta", Text: err.Error()}}}
		}
		r := Reason{
			Kind: "conflict",
			Text: fmt.Sprintf("%s 声明与 %s %s 互相冲突", srcLabel, cf.Name, cf.Range),
			Source: srcLabel, SourcePkg: pkg, Target: cf.Name, Range: cf.Range,
			Package: cf.Name, Trace: trace,
		}
		if cf.Reason != "" {
			r.Text = fmt.Sprintf("%s 声明与 %s %s 互相冲突（%s）", srcLabel, cf.Name, cf.Range, cf.Reason)
		}
		if !e.repo.IsPackage(cf.Name) {
			return e.unknownTargetConflict(cf.Name, r)
		}
		target := cf.Name
		r2 := rng
		// 冲突约束：目标版本若满足冲突范围则禁止 => 域收窄为“不满足冲突范围”。
		allowConflict := func(i int) bool {
			return !r2.Match(e.repo.Sorted[target][i].Sem)
		}
		if _, hasDomain := e.domains[target]; hasDomain {
			if c := e.restrict(target, allowConflict, r); c != nil {
				return c
			}
		} else {
			// 目标当前不是任何需求引入的变量：冲突不凭空安装它，
			// 登记为延迟条款，待其被依赖/根/锁/能力引入时再生效。
			e.addDeferredConflict(target, r2, r)
		}
	}
	return nil
}

// ---------- 搜索 ----------

type choice struct {
	kind   int // 0=包变量, 1=能力需求
	key    string
	pkg    string
	idxs   []int
	demand *capDemand
	offers []repo.ProviderOffer
}

// nextChoice 用 MRV（最少候选）选择下一个分支点；并列时按确定性 key。
func (e *engine) nextChoice() (*choice, *Conflict) {
	var best *choice
	bestScore := 1<<31 - 1

	consider := func(ch *choice, score int) {
		if best == nil || score < bestScore || (score == bestScore && ch.key < best.key) {
			best = ch
			bestScore = score
		}
	}

	for _, d := range e.capDemands {
		if e.capSatisfied(d) {
			continue
		}
		feas, fc := e.feasibleOffers(d)
		if fc != nil {
			// 能力的某个提供方在施加延迟冲突时直接矛盾：把能力需求本身与
			// 同源（同一发起包）登记的其他延迟冲突条款并入解释，
			// 让“哪几条要求凑在一起”完整可见。
			fc.Reasons = append(fc.Reasons, d.reason)
			var siblings []Reason
			for _, clauses := range e.deferred {
				for _, cl := range clauses {
					if cl.reason.SourcePkg == d.reason.SourcePkg && cl.reason.SourcePkg != "" {
						siblings = append(siblings, cl.reason)
					}
				}
			}
			sortReasons(siblings)
			fc.Reasons = append(fc.Reasons, siblings...)
			sortReasons(fc.Reasons)
			fc = e.withLocks(fc)
			fc.Title = fmt.Sprintf("能力「%s」的提供方在现有约束下不可选：%s", d.cap, fc.Title)
			if fc.Target == "" {
				fc.Target = d.cap
			}
			return nil, fc
		}
		if len(feas) == 0 {
			return nil, e.capDeadConflict(d)
		}
		consider(&choice{kind: 1, key: fmt.Sprintf("cap:%d", d.id), demand: d, offers: feas}, len(feas))
	}

	for _, pkg := range e.varOrder {
		if !e.required[pkg] {
			continue // 仅作为能力候选出现的包，只能由能力分支选择
		}
		if _, ok := e.assigned[pkg]; ok {
			continue
		}
		cnt := e.domains[pkg].count()
		if cnt <= 1 {
			continue
		}
		consider(&choice{kind: 0, key: "pkg:" + pkg, pkg: pkg, idxs: e.domains[pkg].indicesDesc()}, cnt)
	}
	return best, nil
}

func (e *engine) search() *Conflict {
	e.stats.SearchNodes++
	if e.maxAttempts > 0 && e.stats.Attempts >= e.maxAttempts {
		return &Conflict{Kind: "budget-exhausted", Title: fmt.Sprintf("达到调试尝试预算 %d，搜索中止", e.maxAttempts)}
	}
	if c := e.propagate(); c != nil {
		return c
	}
	ch, c := e.nextChoice()
	if c != nil {
		return c
	}
	if ch == nil {
		return nil // 全部变量已赋值、全部能力需求已满足
	}
	e.stats.Decisions++

	var branches []BranchConflict
	if ch.kind == 0 {
		pkg := ch.pkg
		for _, idx := range ch.idxs {
			e.stats.Attempts++
			snap := e.snapshot()
			why := e.intro[pkg]
			if ac := e.assign(pkg, idx, why); ac != nil {
				e.undoTo(snap)
				e.stats.Backtracks++
				branches = append(branches, BranchConflict{Candidate: e.versionLabel(pkg, idx), Conflict: ac})
				continue
			}
			if cc := e.search(); cc != nil {
				e.undoTo(snap)
				e.stats.Backtracks++
				tracef("PKG BRANCH FAIL %s attempts=%d", e.versionLabel(pkg, idx), e.stats.Attempts)
				traceConflict(cc, "  ")
				branches = append(branches, BranchConflict{Candidate: e.versionLabel(pkg, idx), Conflict: cc})
				continue
			}
			return nil // 找到解，保留当前状态
		}
		return &Conflict{
			Kind:     "all-candidates-failed",
			Target:   pkg,
			Title:    fmt.Sprintf("包 %s 的 %d 个候选版本全部导致矛盾", pkg, len(ch.idxs)),
			Branches: branches,
		}
	}

	d := ch.demand
	for _, o := range ch.offers {
		e.stats.Attempts++
		snap := e.snapshot()
		offer := o
		if ac := e.assign(o.Pkg, o.VIdx, d.reason); ac != nil {
			e.undoTo(snap)
			e.stats.Backtracks++
			branches = append(branches, BranchConflict{Candidate: offerLabel(e.repo, o), Conflict: ac})
			continue
		}
		d.chosen = &offer
		if cc := e.search(); cc != nil {
			e.undoTo(snap)
			e.stats.Backtracks++
			tracef("CAP BRANCH FAIL %s attempts=%d", offerLabel(e.repo, o), e.stats.Attempts)
			traceConflict(cc, "  ")
			branches = append(branches, BranchConflict{Candidate: offerLabel(e.repo, o), Conflict: cc})
			continue
		}
		return nil
	}
	return &Conflict{
		Kind:    "all-cap-offers-failed",
		Target:  d.cap,
		Title:   fmt.Sprintf("能力「%s」的 %d 个提供方候选全部导致矛盾", d.cap, len(ch.offers)),
		Reasons: []Reason{d.reason},
		Branches: branches,
	}
}

func offerLabel(r *repo.Repo, o repo.ProviderOffer) string {
	return fmt.Sprintf("能力 %s ← %s@%s（能力版本 %s）",
		o.CapName, o.Pkg, r.Sorted[o.Pkg][o.VIdx].Meta.Version, o.CapRaw)
}

// ---------- 解组装 ----------

func (e *engine) isRoot(name string) bool {
	for _, r := range e.req.Roots {
		if r.Name == name {
			return true
		}
	}
	return false
}

func (e *engine) buildSolution() *Solution {
	sol := &Solution{}
	names := make([]string, 0, len(e.assigned))
	for p := range e.assigned {
		names = append(names, p)
	}
	sort.Strings(names)

	chosenCap := map[string]string{} // pkg@idx -> cap
	for _, d := range e.capDemands {
		if d.chosen != nil {
			key := fmt.Sprintf("%s#%d", d.chosen.Pkg, d.chosen.VIdx)
			chosenCap[key] = d.cap
		}
	}

	for _, p := range names {
		idx := e.assigned[p]
		vv := e.repo.Sorted[p][idx]
		role := "dependency"
		if _, locked := e.req.Locks[p]; locked {
			role = "locked"
		} else if e.isRoot(p) {
			role = "root"
		}
		capFor := chosenCap[fmt.Sprintf("%s#%d", p, idx)]
		if capFor != "" && role == "dependency" {
			role = "cap-provider"
		}
		sol.Packages = append(sol.Packages, Selected{
			Name: p, Version: vv.Meta.Version, VIdx: idx, Role: role, CapFor: capFor,
		})
	}

	// 依赖边（真实包 + 能力）。
	for _, p := range names {
		idx := e.assigned[p]
		vm := e.repo.Sorted[p][idx].Meta
		for i := range vm.Dependencies {
			d := &vm.Dependencies[i]
			if d.Feature != "" && !e.feat[d.Feature] {
				continue
			}
			fromVer := vm.Version
			if e.repo.IsPackage(d.Name) {
				toIdx, ok := e.assigned[d.Name]
				if !ok {
					continue // 不应发生：求解成功意味着所有目标已赋值
				}
				sol.Edges = append(sol.Edges, Edge{
					From: p, To: d.Name, FromVer: fromVer,
					ToVer: e.repo.Sorted[d.Name][toIdx].Meta.Version,
					Kind: "dep", Range: d.Range, Feature: d.Feature,
				})
				continue
			}
			// 能力依赖：找到对应的已满足需求及其选中报价。
			var chosen *repo.ProviderOffer
			for _, dmd := range e.capDemands {
				if dmd.cap == d.Name && dmd.sourcePkg == p && dmd.sourceVer == fromVer && dmd.rawRange == d.Range {
					if dmd.chosen != nil {
						ch := *dmd.chosen
						chosen = &ch
						break
					}
				}
			}
			if chosen == nil {
				// 兜底：在已选包中找一个满足范围的提供方（确定性取第一个）。
				rng, _ := semver.ParseRange(d.Range)
				for _, q := range names {
					qi := e.assigned[q]
					qv := e.repo.Sorted[q][qi]
					for _, prov := range qv.Meta.Provides {
						if prov.Name == d.Name {
							cs, _ := semver.Parse(prov.Version)
							if rng.Match(cs) {
								ch := repo.ProviderOffer{Pkg: q, VIdx: qi, CapRaw: prov.Version, CapSem: cs}
								chosen = &ch
							}
						}
					}
					if chosen != nil {
						break
					}
				}
			}
			if chosen != nil {
				sol.Edges = append(sol.Edges, Edge{
					From: p, To: chosen.Pkg, FromVer: fromVer,
					ToVer: e.repo.Sorted[chosen.Pkg][chosen.VIdx].Meta.Version,
					Kind: "cap-dep", Range: d.Range, Feature: d.Feature, Capability: d.Name,
				})
			}
		}

		// 冲突关系边（选中版本声明的冲突，且目标也在解中）。
		for i := range vm.Conflicts {
			cf := &vm.Conflicts[i]
			toIdx, ok := e.assigned[cf.Name]
			if !ok {
				continue
			}
			rng, _ := semver.ParseRange(cf.Range)
			toSem := e.repo.Sorted[cf.Name][toIdx].Sem
			sol.Edges = append(sol.Edges, Edge{
				From: p, To: cf.Name, FromVer: vm.Version,
				ToVer: e.repo.Sorted[cf.Name][toIdx].Meta.Version,
				Kind: "conflict", Range: cf.Range, ConflictOK: !rng.Match(toSem),
			})
		}
	}

	sort.SliceStable(sol.Edges, func(i, j int) bool {
		a, b := sol.Edges[i], sol.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Range < b.Range
	})
	return sol
}
