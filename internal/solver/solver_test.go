package solver_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"depsolver/internal/repo"
	"depsolver/internal/semver"
	"depsolver/internal/solver"
)

// validateSolution 用与求解器组装无关的独立逻辑逐条核对 Go 返回的解。
func validateSolution(t *testing.T, r *repo.Repo, req solver.Request, sol *solver.Solution) []string {
	t.Helper()
	var errs []string
	sel := map[string]string{}
	for _, p := range sol.Packages {
		if _, dup := sel[p.Name]; dup {
			errs = append(errs, "重复包 "+p.Name)
		}
		sel[p.Name] = p.Version
		if r.PkgByName[p.Name] == nil {
			errs = append(errs, "未知包 "+p.Name)
		}
	}
	feats := map[string]bool{}
	for _, f := range req.Features {
		feats[f] = true
	}
	for name, lv := range req.Locks {
		if sel[name] == "" {
			errs = append(errs, "锁定包未安装: "+name)
			continue
		}
		v, _ := semver.Parse(sel[name])
		lvv, _ := semver.Parse(lv)
		if v.Compare(lvv) != 0 {
			errs = append(errs, "锁定违反 "+name)
		}
	}
	for _, root := range req.Roots {
		rr, _ := semver.ParseRange(root.Range)
		if r.IsPackage(root.Name) {
			v, err := semver.Parse(sel[root.Name])
			if err != nil || !rr.Match(v) {
				errs = append(errs, "根要求不满足 "+root.Name)
			}
		} else if offers, ok := r.Providers[root.Name]; ok {
			hit := false
			for _, o := range offers {
				if sel[o.Pkg] == r.Sorted[o.Pkg][o.VIdx].Meta.Version && rr.Match(o.CapSem) {
					hit = true
				}
			}
			if !hit {
				errs = append(errs, "根能力未满足 "+root.Name)
			}
		} else {
			errs = append(errs, "根目标不存在 "+root.Name)
		}
	}
	for _, sp := range sol.Packages {
		p := r.PkgByName[sp.Name]
		if p == nil {
			continue
		}
		var vm *repo.VersionMeta
		for i := range p.Versions {
			if p.Versions[i].Version == sp.Version {
				vm = &p.Versions[i]
			}
		}
		if vm == nil {
			errs = append(errs, "版本不存在 "+sp.Name+"@"+sp.Version)
			continue
		}
		for _, d := range vm.Dependencies {
			if d.Feature != "" && !feats[d.Feature] {
				continue
			}
			rr, err := semver.ParseRange(d.Range)
			if err != nil {
				errs = append(errs, "坏范围 "+d.Range)
				continue
			}
			if r.IsPackage(d.Name) {
				tv := sel[d.Name]
				v, _ := semver.Parse(tv)
				if tv == "" || !rr.Match(v) {
					errs = append(errs, fmt.Sprintf("依赖不满足 %s@%s -> %s %s 实际 %s", sp.Name, sp.Version, d.Name, d.Range, tv))
				}
			} else {
				sat := false
				for _, o := range r.Providers[d.Name] {
					if sel[o.Pkg] == r.Sorted[o.Pkg][o.VIdx].Meta.Version && rr.Match(o.CapSem) {
						sat = true
					}
				}
				if !sat {
					errs = append(errs, "能力依赖不满足 "+sp.Name+" -> "+d.Name+" "+d.Range)
				}
			}
		}
		for _, c := range vm.Conflicts {
			if r.IsPackage(c.Name) && sel[c.Name] != "" {
				rr, _ := semver.ParseRange(c.Range)
				v, _ := semver.Parse(sel[c.Name])
				if rr.Match(v) {
					errs = append(errs, fmt.Sprintf("冲突被违反 %s@%s vs %s@%s (%s)", sp.Name, sp.Version, c.Name, sel[c.Name], c.Range))
				}
			}
		}
	}
	return errs
}

func buildRepo(t *testing.T, pkgs ...*repo.Package) *repo.Repo {
	t.Helper()
	r := &repo.Repo{Format: repo.FormatVersion, Packages: pkgs}
	if err := repo.BuildIndex(r); err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	return r
}

func vm(ver string, deps []repo.Dependency, confs []repo.Conflict, provs []repo.Provide) repo.VersionMeta {
	return repo.VersionMeta{Version: ver, Dependencies: deps, Conflicts: confs, Provides: provs}
}

func TestBasicResolveAndValidate(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "app", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "lib", Range: ">=1.0.0,<2.0.0"}}, nil, nil),
			vm("1.1.0", []repo.Dependency{{Name: "lib", Range: ">=1.0.0,<2.0.0"}}, nil, nil),
		}},
		&repo.Package{Name: "lib", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, nil), vm("1.5.0", nil, nil, nil), vm("2.0.0", nil, nil, nil),
		}},
	)
	req := solver.Request{Roots: []solver.RootReq{{Name: "app", Range: "^1.0.0"}}}
	res := solver.Solve(r, req)
	if !res.OK {
		t.Fatalf("应可解: %s", res.Conflict.Title)
	}
	if errs := validateSolution(t, r, req, res.Solution); len(errs) > 0 {
		t.Fatalf("解核对失败: %v", errs)
	}
	sel := map[string]string{}
	for _, p := range res.Solution.Packages {
		sel[p.Name] = p.Version
	}
	if sel["app"] != "1.1.0" || sel["lib"] != "1.5.0" {
		t.Fatalf("期望最新兼容 app=1.1.0 lib=1.5.0, got %v", sel)
	}
}

func TestDisjointRangesUnsat(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "lib", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, nil), vm("2.0.0", nil, nil, nil), vm("3.0.0", nil, nil, nil)}},
		&repo.Package{Name: "a", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "lib", Range: ">=2.0.0,<3.0.0"}}, nil, nil)}},
		&repo.Package{Name: "b", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "lib", Range: ">=3.0.0,<4.0.0"}}, nil, nil)}},
	)
	req := solver.Request{Roots: []solver.RootReq{{Name: "a", Range: "*"}, {Name: "b", Range: "*"}}}
	res := solver.Solve(r, req)
	if res.OK {
		t.Fatal("双区间不相交应无解")
	}
	blob, _ := json.Marshal(res.Conflict)
	if !strings.Contains(string(blob), "lib") {
		t.Fatalf("冲突树应点名 lib: %s", blob)
	}
}

func TestLockNamedInExplanation(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "lib", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, nil), vm("1.5.0", nil, nil, nil), vm("2.0.0", nil, nil, nil)}},
		&repo.Package{Name: "app", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "lib", Range: ">=2.0.0,<3.0.0"}}, nil, nil)}},
	)
	req := solver.Request{
		Roots: []solver.RootReq{{Name: "app", Range: "*"}},
		Locks: map[string]string{"lib": "1.5.0"},
	}
	res := solver.Solve(r, req)
	if res.OK {
		t.Fatal("锁定旧版与新区间冲突应无解")
	}
	blob, _ := json.Marshal(res.Conflict)
	s := string(blob)
	if !strings.Contains(s, "lib") || !strings.Contains(s, "1.5.0") || !strings.Contains(s, `"locked":true`) {
		t.Fatalf("冲突应点名锁定 lib@1.5.0 且标记 locked: %s", blob)
	}
	req2 := req
	req2.Locks = nil
	if res2 := solver.Solve(r, req2); !res2.OK {
		t.Fatalf("去锁应可解: %s", res2.Conflict.Title)
	}
}

func TestConflictDeclaration(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "lib", Versions: []repo.VersionMeta{
			vm("2.0.0", nil, nil, nil), vm("2.5.0", nil, nil, nil), vm("3.0.0", nil, nil, nil)}},
		&repo.Package{Name: "app", Versions: []repo.VersionMeta{
			vm("1.0.0",
				[]repo.Dependency{{Name: "lib", Range: ">=2.0.0,<4.0.0"}},
				[]repo.Conflict{{Name: "lib", Range: ">=3.0.0"}}, nil)}},
	)
	req := solver.Request{Roots: []solver.RootReq{{Name: "app", Range: "*"}}}
	res := solver.Solve(r, req)
	if !res.OK {
		t.Fatalf("冲突避让后应有解: %s", res.Conflict.Title)
	}
	if errs := validateSolution(t, r, req, res.Solution); len(errs) > 0 {
		t.Fatalf("解违反冲突/约束: %v", errs)
	}
	for _, p := range res.Solution.Packages {
		if p.Name == "lib" && p.Version == "3.0.0" {
			t.Fatal("不应选中与冲突声明抵触的 3.0.0")
		}
	}
}

func TestOptionalFeatureGate(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "lib", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, nil), vm("2.0.0", nil, nil, nil)}},
		&repo.Package{Name: "app", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "lib", Range: ">=2.0.0", Optional: true, Feature: "raster"}}, nil, nil)}},
	)
	resOff := solver.Solve(r, solver.Request{Roots: []solver.RootReq{{Name: "app", Range: "*"}}})
	if !resOff.OK || len(resOff.Solution.Packages) != 1 {
		t.Fatalf("特性关闭时不应引入 lib: ok=%v pkgs=%d", resOff.OK, len(resOff.Solution.Packages))
	}
	reqOn := solver.Request{Roots: []solver.RootReq{{Name: "app", Range: "*"}}, Features: []string{"raster"}}
	resOn := solver.Solve(r, reqOn)
	if !resOn.OK {
		t.Fatalf("特性启用后应可解: %s", resOn.Conflict.Title)
	}
	if errs := validateSolution(t, r, reqOn, resOn.Solution); len(errs) > 0 {
		t.Fatalf("核对失败: %v", errs)
	}
}

func TestCapabilitySelectionDeterministic(t *testing.T) {
	r := buildRepo(t,
		&repo.Package{Name: "prov-a", Kind: "provider", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, []repo.Provide{{Name: "cap-x", Version: "1.0.0"}}),
			vm("2.0.0", nil, nil, []repo.Provide{{Name: "cap-x", Version: "2.0.0"}})}},
		&repo.Package{Name: "prov-b", Kind: "provider", Versions: []repo.VersionMeta{
			vm("1.0.0", nil, nil, []repo.Provide{{Name: "cap-x", Version: "1.0.0"}}),
			vm("1.5.0", nil, nil, []repo.Provide{{Name: "cap-x", Version: "1.5.0"}})}},
		&repo.Package{Name: "app", Versions: []repo.VersionMeta{
			vm("1.0.0", []repo.Dependency{{Name: "cap-x", Range: ">=1.0.0,<2.0.0"}}, nil, nil)}},
	)
	req := solver.Request{Roots: []solver.RootReq{{Name: "app", Range: "*"}}}
	res := solver.Solve(r, req)
	if !res.OK {
		t.Fatalf("能力请求应可解: %s", res.Conflict.Title)
	}
	if errs := validateSolution(t, r, req, res.Solution); len(errs) > 0 {
		t.Fatalf("能力解核对失败: %v", errs)
	}
	sel := map[string]string{}
	for _, p := range res.Solution.Packages {
		sel[p.Name] = p.Version
	}
	// 只应安装 app 与按规则选中的 prov-b@1.5.0（最高满足能力版本），不应额外装 prov-a。
	if sel["prov-b"] != "1.5.0" || sel["prov-a"] != "" || len(sel) != 2 {
		t.Fatalf("应只选 prov-b@1.5.0，got %v", sel)
	}
	res2 := solver.Solve(r, req)
	b1, _ := json.Marshal(stripTime(res))
	b2, _ := json.Marshal(stripTime(res2))
	if string(b1) != string(b2) {
		t.Fatal("同请求结果不确定")
	}
}

func stripTime(r *solver.Result) *solver.Result {
	c := *r
	c.Stats.DurationMS = 0
	return &c
}

// oracleValid 在给定全相关包版本赋值下，按请求语义正向闭包校验（穷举 oracle）。
func oracleValid(r *repo.Repo, req solver.Request, sel map[string]string, feats map[string]bool) bool {
	for n, lv := range req.Locks {
		if sel[n] != lv {
			return false
		}
	}
	for _, root := range req.Roots {
		rr, _ := semver.ParseRange(root.Range)
		if r.IsPackage(root.Name) {
			v, err := semver.Parse(sel[root.Name])
			if err != nil || !rr.Match(v) {
				return false
			}
		} else if offers, ok := r.Providers[root.Name]; ok {
			hit := false
			for _, o := range offers {
				if sel[o.Pkg] == r.Sorted[o.Pkg][o.VIdx].Meta.Version && rr.Match(o.CapSem) {
					hit = true
				}
			}
			if !hit {
				return false
			}
		} else {
			return false
		}
	}
	// 正向闭包：从根出发，只对“被需要”的已选版本施加约束。
	needed := map[string]bool{}
	queue := []string{}
	mark := func(n string) {
		if r.IsPackage(n) && !needed[n] {
			needed[n] = true
			queue = append(queue, n)
		}
	}
	for _, root := range req.Roots {
		if r.IsPackage(root.Name) {
			mark(root.Name)
		} else if offers, ok := r.Providers[root.Name]; ok {
			for _, o := range offers {
				if sel[o.Pkg] == r.Sorted[o.Pkg][o.VIdx].Meta.Version {
					mark(o.Pkg)
				}
			}
		}
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		ver := sel[p]
		var vm *repo.VersionMeta
		for i := range r.PkgByName[p].Versions {
			if r.PkgByName[p].Versions[i].Version == ver {
				vm = &r.PkgByName[p].Versions[i]
			}
		}
		if vm == nil {
			return false
		}
		for _, d := range vm.Dependencies {
			if d.Feature != "" && !feats[d.Feature] {
				continue
			}
			rr, _ := semver.ParseRange(d.Range)
			if r.IsPackage(d.Name) {
				tv := sel[d.Name]
				v, err := semver.Parse(tv)
				if err != nil || !rr.Match(v) {
					return false
				}
				mark(d.Name)
			} else if _, ok := r.Providers[d.Name]; ok {
				sat := false
				for _, o := range r.Providers[d.Name] {
					if sel[o.Pkg] == r.Sorted[o.Pkg][o.VIdx].Meta.Version && rr.Match(o.CapSem) {
						sat = true
						mark(o.Pkg)
					}
				}
				if !sat {
					return false
				}
			} else {
				return false
			}
		}
		for _, c := range vm.Conflicts {
			// 冲突只有在目标包也属于请求闭包（实际会被安装）时才生效。
			if needed[c.Name] && sel[c.Name] != "" {
				rr, _ := semver.ParseRange(c.Range)
				v, _ := semver.Parse(sel[c.Name])
				if rr.Match(v) {
					return false
				}
			}
		}
	}
	return true
}

func TestBruteForceRandomRepos(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	for iter := 0; iter < 150; iter++ {
		nPkg := 3 + rng.Intn(4) // 3-6 包
		names := make([]string, nPkg)
		for i := range names {
			names[i] = fmt.Sprintf("p%d", i) // 先预填全部名字，避免选到未初始化目标
		}
		var pkgs []*repo.Package
		for i := 0; i < nPkg; i++ {
			nVer := 1 + rng.Intn(4) // 1-4 版本
			vers := make([]repo.VersionMeta, 0, nVer)
			for v := 0; v < nVer; v++ {
				ver := fmt.Sprintf("%d.%d.0", 1+v/4, v%4) // 包内唯一递增
				deps := []repo.Dependency{}
				confs := []repo.Conflict{}
				for e := 0; e < rng.Intn(3); e++ {
					tgt := names[rng.Intn(nPkg)]
					rrChoices := []string{"*", ">=1.0.0,<9.0.0", fmt.Sprintf("=%s", fmt.Sprintf("%d.%d.0", 1+rng.Intn(2), rng.Intn(3))), ">=1.0.0"}
					d := repo.Dependency{Name: tgt, Range: rrChoices[rng.Intn(len(rrChoices))]}
					if rng.Intn(3) == 0 {
						d.Feature = "f"
						d.Optional = true
					}
					deps = append(deps, d)
				}
				if rng.Intn(3) == 0 {
					confs = append(confs, repo.Conflict{Name: names[rng.Intn(nPkg)], Range: fmt.Sprintf(">=%d.0.0", 1+rng.Intn(3))})
				}
				vers = append(vers, vm(ver, deps, confs, nil))
			}
			pkgs = append(pkgs, &repo.Package{Name: names[i], Versions: vers})
		}
		r := buildRepo(t, pkgs...)
		root := names[rng.Intn(nPkg)]
		req := solver.Request{Roots: []solver.RootReq{{Name: root, Range: []string{"*", ">=1.0.0", "^1.0.0"}[rng.Intn(3)]}}}
		feats := map[string]bool{}
		if rng.Intn(2) == 0 {
			req.Features = []string{"f"}
			feats["f"] = true
		}
		goRes := solver.Solve(r, req)
		goOK := goRes.OK

		// 相关集 = 全部小包（测试仓库本来就小），枚举笛卡尔积。
		total := 1
		for _, p := range pkgs {
			total *= len(p.Versions)
		}
		oracleOK := false
		for combo := 0; combo < total && !oracleOK; combo++ {
			x := combo
			sel := map[string]string{}
			for _, n := range names {
				k := len(r.Sorted[n])
				idx := x % k
				x /= k
				sel[n] = r.Sorted[n][idx].Meta.Version
			}
			if oracleValid(r, req, sel, feats) {
				oracleOK = true
			}
		}
		if goOK != oracleOK {
			t.Fatalf("iter %d req=%+v: Go=%v 穷举=%v conflict=%s", iter, req, goOK, oracleOK,
				func() string { if goRes.Conflict != nil { return goRes.Conflict.Title }; return "" }())
		}
		if goOK {
			if errs := validateSolution(t, r, req, goRes.Solution); len(errs) > 0 {
				t.Fatalf("iter %d Go 解未通过独立核对: %v", iter, errs)
			}
		}
	}
}
