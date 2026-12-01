package gen

import (
	"fmt"
	"math/rand"

	"depsolver/internal/repo"
	"depsolver/internal/solver"
)

// scenario 是一组埋点包与围绕它们构造的请求用例。
type scenario struct {
	Packages []*repo.Package
	Cases    []Case
}

func depOf(name, rangeStr string) repo.Dependency {
	return repo.Dependency{Name: name, Range: rangeStr}
}

func featDepOf(name, rangeStr, feature string) repo.Dependency {
	return repo.Dependency{Name: name, Range: rangeStr, Optional: true, Feature: feature}
}

func conflictOf(name, rangeStr, reason string) repo.Conflict {
	return repo.Conflict{Name: name, Range: rangeStr, Reason: reason}
}

func provideOf(name, ver string) repo.Provide {
	return repo.Provide{Name: name, Version: ver}
}

func plantedCase(req solver.Request, tags []string, info *PlantedInfo, unlocked, featureOff *solver.Request) Case {
	c := Case{Request: req, Tags: tags, Planted: info}
	if unlocked != nil {
		u := *unlocked
		c.Unlocked = &u
	}
	if featureOff != nil {
		f := *featureOff
		c.FeatureOff = &f
	}
	return c
}

// buildScenarios 构造 n 个埋点场景（模板按固定种子轮转/随机选取）。
func buildScenarios(rng *rand.Rand, n int) []scenario {
	templates := []func(int) scenario{
		scenDisjointRanges,
		scenSelfConflict,
		scenLockDisjoint,
		scenLockCrossRoot,
		scenCapVersionGap,
		scenCapAllConflicted,
		scenCapSelectSat,
		scenDeepChain,
		scenFeatureGate,
		scenConflictPruneSat,
	}
	out := make([]scenario, 0, n)
	for i := 0; i < n; i++ {
		t := templates[rng.Intn(len(templates))]
		out = append(out, t(i + 1))
	}
	return out
}

// 1) 双根请求把同一个共享库逼到互不相交的版本区间。
func scenDisjointRanges(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-dr", sid)
	lib, a, b := p+"-lib", p+"-app-a", p+"-app-b"
	libPkg := pkgWith(lib, "埋点·双区间共享库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.5.0", nil, nil, nil, ""),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.4.1", nil, nil, nil, ""),
		vmeta("3.0.0", nil, nil, nil, ""), vmeta("3.2.0", nil, nil, nil, ""),
		vmeta("4.0.0", nil, nil, nil, ""),
	})
	depA := []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}
	depB := []repo.Dependency{depOf(lib, ">=3.0.0,<4.0.0")}
	aPkg := pkgWith(a, "埋点·应用A（要 2.x 库）", "plant", []repo.VersionMeta{
		vmeta("1.0.0", depA, nil, nil, ""), vmeta("1.1.0", depA, nil, nil, ""),
	})
	bPkg := pkgWith(b, "埋点·应用B（要 3.x 库）", "plant", []repo.VersionMeta{
		vmeta("1.0.0", depB, nil, nil, ""), vmeta("1.2.0", depB, nil, nil, ""),
	})
	mainReq := solver.Request{Roots: []solver.RootReq{{Name: a, Range: ">=1.0.0"}, {Name: b, Range: ">=1.0.0"}}}
	main := plantedCase(mainReq, []string{"planted", "disjoint-ranges"},
		&PlantedInfo{Scenario: "disjoint-ranges", ExpectOK: false, WitnessPackages: []string{lib, a, b}}, nil, nil)
	ca := plantedCase(solver.Request{Roots: []solver.RootReq{{Name: a, Range: ">=1.0.0"}}},
		[]string{"planted", "control-sat"},
		&PlantedInfo{Scenario: "disjoint-ranges", ExpectOK: true, WitnessPackages: []string{lib, a}}, nil, nil)
	cb := plantedCase(solver.Request{Roots: []solver.RootReq{{Name: b, Range: ">=1.0.0"}}},
		[]string{"planted", "control-sat"},
		&PlantedInfo{Scenario: "disjoint-ranges", ExpectOK: true, WitnessPackages: []string{lib, b}}, nil, nil)
	return scenario{Packages: []*repo.Package{libPkg, aPkg, bPkg}, Cases: []Case{main, ca, cb}}
}

// 2) 同一个版本既依赖某区间、又声明与该区间全部版本冲突 => 自相矛盾。
func scenSelfConflict(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-sc", sid)
	core, app, clean := p+"-core", p+"-app", p+"-app-clean"
	corePkg := pkgWith(core, "埋点·冲突核心库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.5.0", nil, nil, nil, ""),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.3.0", nil, nil, nil, ""),
		vmeta("3.0.0", nil, nil, nil, ""),
	})
	badApp := pkgWith(app, "埋点·自相矛盾应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0",
			[]repo.Dependency{depOf(core, ">=2.0.0,<4.0.0")},
			[]repo.Conflict{conflictOf(core, ">=2.0.0", "该应用的两条集成线互斥，不能同时启用")},
			nil, ""),
	})
	goodApp := pkgWith(clean, "埋点·无冲突对照应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(core, ">=2.0.0,<4.0.0")}, nil, nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}},
		[]string{"planted", "self-conflict"},
		&PlantedInfo{Scenario: "self-conflict", ExpectOK: false, WitnessPackages: []string{core, app}}, nil, nil)
	ctrl := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: clean, Range: ">=1.0.0"}}},
		[]string{"planted", "control-sat"},
		&PlantedInfo{Scenario: "self-conflict", ExpectOK: true, WitnessPackages: []string{core, clean}}, nil, nil)
	return scenario{Packages: []*repo.Package{corePkg, badApp, goodApp}, Cases: []Case{main, ctrl}}
}

// 3) 锁定共享库到旧版，而应用要求新区间 => 锁定是矛盾的直接原因。
func scenLockDisjoint(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-lk", sid)
	lib, app := p+"-lib", p+"-app"
	libPkg := pkgWith(lib, "埋点·锁定区间库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.2.0", nil, nil, nil, ""),
		vmeta("1.5.0", nil, nil, nil, "被锁定的旧版"),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.3.0", nil, nil, nil, ""),
	})
	appPkg := pkgWith(app, "埋点·要求新库的应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
		vmeta("1.1.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
	})
	lockedReq := solver.Request{
		Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}},
		Locks: map[string]string{lib: "1.5.0"},
	}
	unlockedReq := solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}}
	main := plantedCase(lockedReq, []string{"planted", "lock-disjoint", "lock"},
		&PlantedInfo{Scenario: "lock-disjoint", ExpectOK: false,
			WitnessPackages: []string{lib, app}, WitnessLock: lib, WitnessLockVersion: "1.5.0"},
		&unlockedReq, nil)
	ctrl := plantedCase(unlockedReq, []string{"planted", "control-sat", "unlocked"},
		&PlantedInfo{Scenario: "lock-disjoint", ExpectOK: true, WitnessPackages: []string{lib, app}}, nil, nil)
	return scenario{Packages: []*repo.Package{libPkg, appPkg}, Cases: []Case{main, ctrl}}
}

// 4) 锁定某个根包到旧版本，旧版依赖旧库线，与另一个根要求的新库线冲突。
func scenLockCrossRoot(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-xl", sid)
	lib, xa, xb := p+"-lib", p+"-xa", p+"-xb"
	libPkg := pkgWith(lib, "埋点·跨根锁定库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.4.0", nil, nil, nil, ""),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.5.0", nil, nil, nil, ""),
	})
	xaPkg := pkgWith(xa, "埋点·可锁定的根A", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=1.0.0,<2.0.0")}, nil, nil, "旧版只认 1.x 库"),
		vmeta("2.0.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, "新版认 2.x 库"),
	})
	xbPkg := pkgWith(xb, "埋点·根B（要 2.x 库）", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
		vmeta("1.1.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
	})
	roots := []solver.RootReq{{Name: xa, Range: ">=1.0.0"}, {Name: xb, Range: ">=1.0.0"}}
	lockedOld := solver.Request{Roots: roots, Locks: map[string]string{xa: "1.0.0"}}
	unlocked := solver.Request{Roots: roots}
	main := plantedCase(lockedOld, []string{"planted", "lock-cross-root", "lock"},
		&PlantedInfo{Scenario: "lock-cross-root", ExpectOK: false,
			WitnessPackages: []string{xa, xb, lib}, WitnessLock: xa, WitnessLockVersion: "1.0.0"},
		&unlocked, nil)
	// 把 xa 锁到新版则与 xb 兼容 => 锁定本身不必然无解，错的是锁的版本。
	lockedNew := solver.Request{Roots: roots, Locks: map[string]string{xa: "2.0.0"}}
	ctrlLockNew := plantedCase(lockedNew, []string{"planted", "control-sat", "lock-compatible"},
		&PlantedInfo{Scenario: "lock-cross-root", ExpectOK: true, WitnessPackages: []string{xa, xb, lib}}, nil, nil)
	return scenario{Packages: []*repo.Package{libPkg, xaPkg, xbPkg}, Cases: []Case{main, ctrlLockNew}}
}

// 5) 能力存在提供方，但所有能力版本都不在请求范围内。
func scenCapVersionGap(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-cv", sid)
	capName, prov, app := p+"-cap", p+"-prov", p+"-app"
	provPkg := pkgWith(prov, "埋点·能力提供方（旧能力线）", "provider", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, []repo.Provide{provideOf(capName, "1.0.0")}, ""),
		vmeta("1.1.0", nil, nil, []repo.Provide{provideOf(capName, "1.1.0")}, ""),
		vmeta("1.2.0", nil, nil, []repo.Provide{provideOf(capName, "1.2.0")}, ""),
	})
	appPkg := pkgWith(app, "埋点·要求新能力的应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(capName, ">=2.0.0")}, nil, nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}},
		[]string{"planted", "cap-version-gap"},
		&PlantedInfo{Scenario: "cap-version-gap", ExpectOK: false, WitnessPackages: []string{capName, prov, app}}, nil, nil)
	return scenario{Packages: []*repo.Package{provPkg, appPkg}, Cases: []Case{main}}
}

// 6) 能力的全部提供方都被冲突声明禁止 => 能力无人可选。
func scenCapAllConflicted(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-cc", sid)
	capName, p1, p2, app := p+"-cap", p+"-p1", p+"-p2", p+"-app"
	p1Pkg := pkgWith(p1, "埋点·能力提供方1", "provider", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, []repo.Provide{provideOf(capName, "1.0.0")}, ""),
		vmeta("1.2.0", nil, nil, []repo.Provide{provideOf(capName, "1.2.0")}, ""),
	})
	p2Pkg := pkgWith(p2, "埋点·能力提供方2", "provider", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, []repo.Provide{provideOf(capName, "1.0.0")}, ""),
		vmeta("1.1.0", nil, nil, []repo.Provide{provideOf(capName, "1.1.0")}, ""),
	})
	appPkg := pkgWith(app, "埋点·禁用全部提供方的应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0",
			[]repo.Dependency{depOf(capName, ">=1.0.0")},
			[]repo.Conflict{
				conflictOf(p1, "*", "该应用与提供方1全线不兼容"),
				conflictOf(p2, "*", "该应用与提供方2全线不兼容"),
			}, nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}},
		[]string{"planted", "cap-all-conflicted", "conflict"},
		&PlantedInfo{Scenario: "cap-all-conflicted", ExpectOK: false, WitnessPackages: []string{capName, p1, p2, app}}, nil, nil)
	return scenario{Packages: []*repo.Package{p1Pkg, p2Pkg, appPkg}, Cases: []Case{main}}
}

// 7) 能力多提供方按确定性规则选择（最高满足能力版本优先）；锁定提供方也可满足。
func scenCapSelectSat(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-cs", sid)
	capName, p1, p2, app := p+"-cap", p+"-p1", p+"-p2", p+"-app"
	p1Pkg := pkgWith(p1, "埋点·能力提供方甲", "provider", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, []repo.Provide{provideOf(capName, "1.0.0")}, ""),
		vmeta("2.0.0", nil, nil, []repo.Provide{provideOf(capName, "2.0.0")}, ""),
	})
	p2Pkg := pkgWith(p2, "埋点·能力提供方乙", "provider", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, []repo.Provide{provideOf(capName, "1.0.0")}, ""),
		vmeta("1.5.0", nil, nil, []repo.Provide{provideOf(capName, "1.5.0")}, ""),
	})
	appPkg := pkgWith(app, "埋点·使用能力的应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(capName, ">=1.0.0,<2.0.0")}, nil, nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}},
		[]string{"planted", "cap-select", "sat"},
		&PlantedInfo{Scenario: "cap-select-sat", ExpectOK: true, WitnessPackages: []string{capName, p1, p2, app}}, nil, nil)
	// 锁定甲的 1.0.0：其能力版本 1.0.0 在范围内，解应选甲（锁定优先）。
	locked := solver.Request{
		Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}},
		Locks: map[string]string{p1: "1.0.0"},
	}
	lockCase := plantedCase(locked, []string{"planted", "cap-select", "lock", "sat"},
		&PlantedInfo{Scenario: "cap-select-sat", ExpectOK: true, WitnessPackages: []string{capName, p1, app},
			WitnessLock: p1, WitnessLockVersion: "1.0.0"}, nil, nil)
	return scenario{Packages: []*repo.Package{p1Pkg, p2Pkg, appPkg}, Cases: []Case{main, lockCase}}
}

// 8) 三层传递链把共享库逼到不相交区间。
func scenDeepChain(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-dc", sid)
	root, a, b, lib := p+"-root", p+"-a", p+"-b", p+"-lib"
	libPkg := pkgWith(lib, "埋点·深链末端库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.9.0", nil, nil, nil, ""),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.8.0", nil, nil, nil, ""),
	})
	rootPkg := pkgWith(root, "埋点·链根", "plant", []repo.VersionMeta{
		vmeta("1.0.0",
			[]repo.Dependency{depOf(a, ">=1.0.0,<2.0.0"), depOf(b, ">=1.0.0,<2.0.0")}, nil, nil, ""),
	})
	aPkg := pkgWith(a, "埋点·链A（→2.x 库）", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
		vmeta("1.5.0", []repo.Dependency{depOf(lib, ">=2.0.0,<3.0.0")}, nil, nil, ""),
	})
	bPkg := pkgWith(b, "埋点·链B（→1.x 库）", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=1.0.0,<2.0.0")}, nil, nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: root, Range: ">=1.0.0"}}},
		[]string{"planted", "deep-chain"},
		&PlantedInfo{Scenario: "deep-chain", ExpectOK: false, WitnessPackages: []string{root, a, b, lib}}, nil, nil)
	return scenario{Packages: []*repo.Package{rootPkg, aPkg, bPkg, libPkg}, Cases: []Case{main}}
}

// 9) 特性门控的可选依赖：不启用特性可解，启用后与常驻依赖矛盾。
func scenFeatureGate(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-fg", sid)
	feature := "plant-feature-" + fmt.Sprintf("%03d", sid)
	lib, app, base := p+"-lib", p+"-app", p+"-base"
	libPkg := pkgWith(lib, "埋点·特性冲突库", "plant", []repo.VersionMeta{
		vmeta("1.0.0", nil, nil, nil, ""), vmeta("1.7.0", nil, nil, nil, ""),
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.6.0", nil, nil, nil, ""),
	})
	// app 的可选依赖仅在特性启用时生效，要求 2.x。
	appPkg := pkgWith(app, "埋点·特性应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{featDepOf(lib, ">=2.0.0,<3.0.0", feature)}, nil, nil,
			"启用特性后才依赖 2.x 库"),
	})
	// base 常驻依赖要求 1.x。
	basePkg := pkgWith(base, "埋点·常驻基础组件", "plant", []repo.VersionMeta{
		vmeta("1.0.0", []repo.Dependency{depOf(lib, ">=1.0.0,<2.0.0")}, nil, nil, ""),
	})
	onReq := solver.Request{
		Roots:    []solver.RootReq{{Name: app, Range: ">=1.0.0"}, {Name: base, Range: ">=1.0.0"}},
		Features: []string{feature},
	}
	offReq := solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}, {Name: base, Range: ">=1.0.0"}}}
	main := plantedCase(onReq, []string{"planted", "feature-gate", "optional"},
		&PlantedInfo{Scenario: "feature-gate", ExpectOK: false, FeatureName: feature,
			WitnessPackages: []string{app, base, lib}},
		nil, &offReq)
	offCase := plantedCase(offReq, []string{"planted", "control-sat", "feature-off"},
		&PlantedInfo{Scenario: "feature-gate", ExpectOK: true, FeatureName: feature,
			WitnessPackages: []string{app, base, lib}}, nil, nil)
	return scenario{Packages: []*repo.Package{libPkg, appPkg, basePkg}, Cases: []Case{main, offCase}}
}

// 10) 冲突声明收窄域但仍有解（验证冲突约束的正确满足与回溯统计）。
func scenConflictPruneSat(sid int) scenario {
	p := fmt.Sprintf("plant-%03d-cp", sid)
	lib, app := p+"-lib", p+"-app"
	libPkg := pkgWith(lib, "埋点·可避让冲突库", "plant", []repo.VersionMeta{
		vmeta("2.0.0", nil, nil, nil, ""), vmeta("2.5.0", nil, nil, nil, ""),
		vmeta("3.0.0", nil, nil, nil, ""), vmeta("3.4.0", nil, nil, nil, ""),
	})
	appPkg := pkgWith(app, "埋点·带冲突避让的应用", "plant", []repo.VersionMeta{
		vmeta("1.0.0",
			[]repo.Dependency{depOf(lib, ">=2.0.0,<4.0.0")},
			[]repo.Conflict{conflictOf(lib, ">=3.0.0", "与 3.x 版本线不兼容")},
			nil, ""),
	})
	main := plantedCase(
		solver.Request{Roots: []solver.RootReq{{Name: app, Range: ">=1.0.0"}}},
		[]string{"planted", "conflict-prune", "sat"},
		&PlantedInfo{Scenario: "conflict-prune-sat", ExpectOK: true, WitnessPackages: []string{lib, app}}, nil, nil)
	return scenario{Packages: []*repo.Package{libPkg, appPkg}, Cases: []Case{main}}
}
