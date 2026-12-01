// Package semver 实现语义化版本号与版本范围的解析、比较和匹配。
//
// 支持的范围语法（多个比较器以逗号或空格分隔时为 AND；"||" 分隔为 OR）：
//
//	1.2.3          精确等于 1.2.3（裸版本号视为 =）
//	=1.2.3 ==1.2.3 精确
//	!=1.2.3        不等
//	>1.2.3 >=1.2.3 <1.2.3 <=1.2.3
//	^1.2.3         兼容版本（>=1.2.3,<2.0.0；^0.2.3 => <0.3.0；^0.0.3 => <0.0.4）
//	~1.2.3         近似版本（>=1.2.3,<1.3.0）
//	*  1.*  1.2.*  通配
//	>=1.0.0,<2.0.0 组合（AND）
//	^1.0.0 || >=3.0.0  组合（OR）
package semver

import (
	"fmt"
	"strconv"
	"strings"
)

// Version 是一个语义化版本。
type Version struct {
	Major int
	Minor int
	Patch int
	Pre   []string // 预发布标识符（按点分割），如 ["rc","1"]
	Build string   // 构建元数据（比较时忽略）
	Raw   string
}

// Parse 解析版本字符串，容忍前导 v/V、空白以及不完整的 主.次 形式。
func Parse(s string) (Version, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return Version{}, fmt.Errorf("空版本号")
	}
	v := Version{Raw: raw}
	t := raw
	if strings.HasPrefix(t, "v") || strings.HasPrefix(t, "V") {
		t = t[1:]
	}
	// 构建元数据
	if i := strings.IndexByte(t, '+'); i >= 0 {
		v.Build = t[i+1:]
		t = t[:i]
	}
	// 预发布
	if i := strings.IndexByte(t, '-'); i >= 0 {
		v.Pre = strings.Split(t[i+1:], ".")
		t = t[:i]
	}
	parts := strings.Split(t, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return Version{}, fmt.Errorf("非法版本号 %q", raw)
	}
	nums := [3]int{0, 0, 0}
	for i, p := range parts {
		if p == "" {
			return Version{}, fmt.Errorf("非法版本号 %q", raw)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Version{}, fmt.Errorf("非法版本号 %q: %w", raw, err)
		}
		nums[i] = n
	}
	v.Major, v.Minor, v.Patch = nums[0], nums[1], nums[2]
	return v, nil
}

// String 返回规范化的 主.次.补丁[-预发布] 形式。
func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Pre) > 0 {
		s += "-" + strings.Join(v.Pre, ".")
	}
	return s
}

// Compare 按语义化版本规则比较：返回 -1/0/1。
// 核心版本不同时按数字比较；核心相同时，无预发布的版本高于有预发布的版本，
// 预发布标识符按 SemVer 规则比较（数字按数值，字符串按字典序，数字 < 字符串）。
func (v Version) Compare(o Version) int {
	if v.Major != o.Major {
		return cmpInt(v.Major, o.Major)
	}
	if v.Minor != o.Minor {
		return cmpInt(v.Minor, o.Minor)
	}
	if v.Patch != o.Patch {
		return cmpInt(v.Patch, o.Patch)
	}
	return comparePre(v.Pre, o.Pre)
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func comparePre(a, b []string) int {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	if len(a) == 0 {
		return 1 // 正式版 > 预发布
	}
	if len(b) == 0 {
		return -1
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := a[i], b[i]
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		switch {
		case xerr == nil && yerr == nil:
			if c := cmpInt(xn, yn); c != 0 {
				return c
			}
		case xerr == nil && yerr != nil:
			return -1 // 数字标识符 < 字符串标识符
		case xerr != nil && yerr == nil:
			return 1
		default:
			if x != y {
				if x < y {
					return -1
				}
				return 1
			}
		}
	}
	return cmpInt(len(a), len(b))
}

// Comparator 是单个比较器（操作符 + 版本）。
type Comparator struct {
	Op string
	V  Version
	// Wildcard 表示带通配段的比较器（如 1.* / 1.2.x）。
	Wildcard bool
	// Any 表示独立的全局通配 * / x / X（匹配任意版本），与 0.* 区分。
	Any bool
	// HasMinor/HasPatch 记录通配/不完整版本给出了哪些段。
	HasMinor bool
	HasPatch bool
}

// Range 是若干 OR 组，每组内的比较器为 AND。
type Range struct {
	Groups [][]Comparator
	Raw    string
}

// ParseRange 解析版本范围字符串。
func ParseRange(s string) (Range, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return Range{}, fmt.Errorf("空版本范围")
	}
	r := Range{Raw: raw}
	// 按 || 拆分 OR 组（注意不要误伤，|| 是两个竖线）
	orParts := splitOR(raw)
	for _, part := range orParts {
		part = strings.TrimSpace(part)
		if part == "" {
			return Range{}, fmt.Errorf("版本范围 %q 含有空组", raw)
		}
		cs, err := parseAND(part)
		if err != nil {
			return Range{}, err
		}
		r.Groups = append(r.Groups, cs)
	}
	if len(r.Groups) == 0 {
		return Range{}, fmt.Errorf("版本范围 %q 无法解析", raw)
	}
	return r, nil
}

func splitOR(s string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '|' && i+1 < len(s) && s[i+1] == '|' {
			out = append(out, cur.String())
			cur.Reset()
			i++
		} else {
			cur.WriteByte(s[i])
		}
	}
	out = append(out, cur.String())
	return out
}

// parseAND 解析一个 AND 组：比较器之间可用逗号或空白分隔。
func parseAND(s string) ([]Comparator, error) {
	// 先按逗号拆，再对每段按空白拆（操作符与版本之间允许空白）。
	var tokens []string
	for _, commaPart := range strings.Split(s, ",") {
		for _, f := range strings.Fields(commaPart) {
			tokens = append(tokens, f)
		}
	}
	var cs []Comparator
	for _, tok := range tokens {
		c, err := parseComparator(tok)
		if err != nil {
			return nil, fmt.Errorf("版本范围 %q: %w", s, err)
		}
		cs = append(cs, c)
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("版本范围 %q 没有比较器", s)
	}
	return cs, nil
}

func parseComparator(tok string) (Comparator, error) {
	tok = strings.TrimSpace(tok)
	ops := []string{">=", "<=", "==", "!=", "^", "~", ">", "<", "="}
	for _, op := range ops {
		if strings.HasPrefix(tok, op) {
			rest := strings.TrimSpace(tok[len(op):])
			c, err := parseVersionPart(rest)
			if err != nil {
				return Comparator{}, err
			}
			c.Op = op
			if op == "==" {
				c.Op = "="
			}
			return c, nil
		}
	}
	// 没有操作符：可能是通配 * / 1.* / 1.2.* 或裸版本
	c, err := parseVersionPart(tok)
	if err != nil {
		return Comparator{}, err
	}
	if c.Wildcard {
		c.Op = "*"
	} else {
		c.Op = "="
	}
	return c, nil
}

// parseVersionPart 解析操作符后面的版本部分，支持 x/X/* 通配段。
func parseVersionPart(part string) (Comparator, error) {
	part = strings.TrimSpace(part)
	if part == "" {
		return Comparator{}, fmt.Errorf("缺少版本号")
	}
	if part == "*" || part == "x" || part == "X" {
		return Comparator{Op: "*", Wildcard: true, Any: true}, nil
	}
	// 去掉前导 v
	t := part
	if strings.HasPrefix(t, "v") || strings.HasPrefix(t, "V") {
		t = t[1:]
	}
	// 分离预发布/构建（通配通常不出现在预发布）
	core := t
	var pre []string
	if i := strings.IndexByte(core, '-'); i >= 0 {
		pre = strings.Split(core[i+1:], ".")
		core = core[:i]
	}
	segs := strings.Split(core, ".")
	c := Comparator{}
	nums := []int{}
	for _, seg := range segs {
		if seg == "*" || seg == "x" || seg == "X" {
			c.Wildcard = true
			break
		}
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return Comparator{}, fmt.Errorf("非法版本段 %q", seg)
		}
		nums = append(nums, n)
	}
	if c.Wildcard {
		// 通配只能出现在最后一段；记录已给出的数字段
		if len(nums) >= 1 {
			c.V.Major = nums[0]
			c.HasMinor = len(nums) >= 2
			if c.HasMinor {
				c.V.Minor = nums[1]
			}
			c.HasPatch = len(nums) >= 3
			if c.HasPatch {
				c.V.Patch = nums[2]
			}
		}
		return c, nil
	}
	if len(segs) > 3 {
		return Comparator{}, fmt.Errorf("版本号段数过多 %q", part)
	}
	for len(nums) < 3 {
		nums = append(nums, 0)
	}
	c.V = Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Pre: pre, Raw: part}
	c.HasMinor = len(segs) >= 2
	c.HasPatch = len(segs) >= 3
	return c, nil
}

// Match 判断版本 v 是否满足范围 r（任一 OR 组满足即可，组内全部满足）。
func (r Range) Match(v Version) bool {
	for _, g := range r.Groups {
		ok := true
		for _, c := range g {
			if !c.match(v) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func (c Comparator) match(v Version) bool {
	switch c.Op {
	case "*":
		if c.Any {
			return true // 独立 * 匹配任意版本
		}
		// 段通配：主版本必须相同；若给出次版本则次版本相同。
		if v.Major != c.V.Major {
			return false
		}
		if c.HasMinor && v.Minor != c.V.Minor {
			return false
		}
		if c.HasPatch && v.Patch != c.V.Patch {
			return false
		}
		return true
	case "=":
		return v.Compare(c.V) == 0
	case "!=":
		return v.Compare(c.V) != 0
	case ">":
		return v.Compare(c.V) > 0
	case ">=":
		return v.Compare(c.V) >= 0
	case "<":
		return v.Compare(c.V) < 0
	case "<=":
		return v.Compare(c.V) <= 0
	case "^":
		return matchCaret(c, v)
	case "~":
		return matchTilde(c, v)
	default:
		return false
	}
}

// matchCaret 实现 npm/Cargo 风格的 ^ 范围。
func matchCaret(c Comparator, v Version) bool {
	base := c.V
	if v.Compare(base) < 0 {
		return false
	}
	var upper Version
	switch {
	case base.Major > 0:
		upper = Version{Major: base.Major + 1}
	case base.Minor > 0:
		upper = Version{Major: 0, Minor: base.Minor + 1}
	default:
		upper = Version{Major: 0, Minor: 0, Patch: base.Patch + 1}
	}
	return v.Compare(upper) < 0
}

// matchTilde 实现 ~ 范围：锁定主.次（若只给主版本则锁定主）。
func matchTilde(c Comparator, v Version) bool {
	base := c.V
	if v.Compare(base) < 0 {
		return false
	}
	var upper Version
	if c.HasMinor {
		upper = Version{Major: base.Major, Minor: base.Minor + 1}
	} else {
		upper = Version{Major: base.Major + 1}
	}
	return v.Compare(upper) < 0
}

// MustParse 用于测试与生成器内部；失败时 panic。
func MustParse(s string) Version {
	v, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return v
}

// MustParseRange 用于测试；失败时 panic。
func MustParseRange(s string) Range {
	r, err := ParseRange(s)
	if err != nil {
		panic(err)
	}
	return r
}
