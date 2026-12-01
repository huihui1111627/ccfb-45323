package gen

import (
	"sort"

	"depsolver/internal/solver"
)

// Example 是网页上一键载入的示例请求。
type Example struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Request     solver.Request `json:"request"`
}

// SelectExamples 从生成的用例中挑选有代表性的示例（正常安装、锁定冲突、
// 特性门控、能力选择、多根组合），并补充一个旗舰工具示例。
func SelectExamples(cases []Case) []Example {
	var out []Example
	add := func(id, title, desc string, req solver.Request) {
		out = append(out, Example{ID: id, Title: title, Description: desc, Request: req})
	}

	// 旗舰工具 + 特性（随机依赖图保证可解）。
	add("flagship", "安装 CASS 数据读取工具（启用栅格/CAD 特性）",
		"测绘院旗舰工具，带多个特性门控依赖，观察零退回快速求解与依赖图。",
		solver.Request{
			Roots:    []solver.RootReq{{Name: "cs-cass-reader", Range: ">=1.0.0"}},
			Features: []string{"raster", "dxf", "projection"},
		})

	// 多根组合。
	add("multi-root", "同时安装正射影像与坐标转换两个工具",
		"多个根请求的依赖会汇合到共享基础库，展示版本区间交集。",
		solver.Request{
			Roots: []solver.RootReq{
				{Name: "cs-ortho-maker", Range: ">=1.0.0"},
				{Name: "cs-coord-convert", Range: ">=1.0.0"},
			},
			Features: []string{"raster", "projection"},
		})

	findTag := func(tag string) *Case {
		for i := range cases {
			for _, t := range cases[i].Tags {
				if t == tag {
					return &cases[i]
				}
			}
		}
		return nil
	}
	findScenario := func(name string) *Case {
		for i := range cases {
			if cases[i].Planted != nil && cases[i].Planted.Scenario == name && cases[i].Planted.ExpectOK == false {
				return &cases[i]
			}
		}
		return nil
	}

	if c := findScenario("lock-disjoint"); c != nil {
		add("lock-conflict", "锁定旧版共享库导致无解（查看锁定解释）",
			"用户把共享库锁到旧版本，而工具要求新主线；解释会明确指出是哪一个锁定造成的。",
			c.Request)
	}
	if c := findScenario("lock-cross-root"); c != nil {
		add("lock-root", "锁定某个根工具的旧版本引发跨包矛盾",
			"锁定的是根包本身（旧版只认旧库线），与另一个根的新库要求冲突。",
			c.Request)
	}
	if c := findScenario("feature-gate"); c != nil {
		add("feature-conflict", "启用特性后触发可选依赖矛盾",
			"不启用特性时可解；启用该特性后，可选依赖把共享库逼到不相交区间。",
			c.Request)
	}
	if c := findScenario("cap-all-conflicted"); c != nil {
		add("cap-conflict", "能力的全部提供方都被冲突声明禁止",
			"包依赖一个能力，但声明与所有提供方全线冲突；观察能力解析与冲突树。",
			c.Request)
	}
	if c := findTag("cap-select"); c != nil {
		add("cap-select", "多提供方能力按规则自动选择",
			"同一个能力有多个包提供，求解器按确定性规则选择满足范围的最高能力版本。",
			c.Request)
	}
	if c := findScenario("disjoint-ranges"); c != nil {
		add("disjoint", "两个工具要求同一底层库的不相交版本区间",
			"经典的“装到一半版本对不上”场景：两条要求凑成矛盾，解释列出具体来源。",
			c.Request)
	}
	if c := findScenario("self-conflict"); c != nil {
		add("self-conflict", "依赖范围与冲突声明自相矛盾",
			"同一个包版本既要求某版本区间、又声明与该区间全部版本冲突。",
			c.Request)
	}

	// 去重（按标题）并稳定排序。
	seen := map[string]bool{}
	uniq := out[:0]
	for _, e := range out {
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		uniq = append(uniq, e)
	}
	sort.SliceStable(uniq, func(i, j int) bool { return uniq[i].ID < uniq[j].ID })
	if len(uniq) == 0 {
		uniq = append(uniq, Example{ID: "empty", Title: "示例", Request: solver.Request{Roots: []solver.RootReq{{Name: "cs-cass-reader", Range: "*"}}}})
	}
	return uniq
}

// ExampleFile 是 examples.json 的根结构。
type ExampleFile struct {
	Title    string    `json:"title"`
	Examples []Example `json:"examples"`
}
