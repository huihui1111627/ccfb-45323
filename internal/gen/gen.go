// Package gen 用固定种子生成自测仓库与安装请求。
//
// 设计要点（保证自测既大规模又可严格核对）：
//   - 随机依赖的版本范围都刻意包含目标包的“当前最新版本”，因此
//     “所有包都选最新版”是随机图的通用可行解；绝大多数随机请求应零退回秒解。
//   - 矛盾通过 scenarios.go 中显式构造的“埋点场景”注入，每个场景带
//     见证包名/锁定名等元数据，供独立检查程序核对解释质量。
//   - 背景冲突只挂在包的非最新版本上且范围排除目标最新版，不破坏通用解。
package gen

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	"depsolver/internal/repo"
	"depsolver/internal/solver"
)

// PlantedInfo 记录一个埋点矛盾场景的见证信息（仅测试脚手架使用，求解器不读取）。
type PlantedInfo struct {
	Scenario           string   `json:"scenario"`
	ExpectOK           bool     `json:"expect_ok"`
	WitnessPackages    []string `json:"witness_packages"`
	WitnessLock        string   `json:"witness_lock,omitempty"`
	WitnessLockVersion string   `json:"witness_lock_version,omitempty"`
	FeatureName        string   `json:"feature_name,omitempty"`
}

// Case 是一个安装请求及其测试标注。
type Case struct {
	ID         string          `json:"id"`
	Request    solver.Request  `json:"request"`
	Tags       []string        `json:"tags"`
	Planted    *PlantedInfo   `json:"planted,omitempty"`
	Unlocked   *solver.Request `json:"unlocked,omitempty"`
	FeatureOff *solver.Request `json:"feature_off,omitempty"`
}

// SmallCase 是小规模仓库上的一个穷举验证用例（每个用例自带仓库）。
type SmallCase struct {
	ID       string         `json:"id"`
	Repo     *repo.Repo     `json:"repo"`
	Request  solver.Request `json:"request"`
	Tags     []string       `json:"tags"`
	ExpectOK bool           `json:"expect_ok"`
}

// Options 控制大仓库生成规模。
type Options struct {
	Seed              int64
	NumPackages       int // 目标总包数（含基础库/工具/能力提供方/埋点包）
	NumRandomRequests int
	NumScenarios      int
	SmallCases        int
}

// FeatureCatalog 是仓库内置的功能特性目录（中文展示名）。
var FeatureCatalog = []repo.Feature{
	{Name: "raster", Title: "栅格处理", Description: "GeoTIFF/IMG 等栅格格式读写、正射校正与影像拼接"},
	{Name: "vector", Title: "矢量处理", Description: "Shapefile/GeoJSON/GDB 等矢量数据读写与编辑"},
	{Name: "3d", Title: "三维建模", Description: "点云、倾斜摄影与三维模型处理"},
	{Name: "cloud", Title: "云协同", Description: "云端数据同步、协同编辑与对象存储"},
	{Name: "report", Title: "报表输出", Description: "测绘成果报表与 PDF 报告生成"},
	{Name: "dxf", Title: "CAD 交换", Description: "DXF/DWG 数据交换与 CAD 内核"},
	{Name: "projection", Title: "投影变换", Description: "坐标系定义与投影转换"},
	{Name: "topology", Title: "拓扑检查", Description: "拓扑关系构建与错误检查"},
	{Name: "spatial-index", Title: "空间索引", Description: "R 树/四叉树空间索引加速"},
	{Name: "batch", Title: "批量任务", Description: "大批量数据批处理与任务调度"},
	{Name: "gps", Title: "GPS 测量", Description: "GNSS/NMEA 数据解析与平差"},
	{Name: "print", Title: "地图打印", Description: "图幅整饰、排版与打印输出"},
	{Name: "geoid", Title: "水准/大地水准面", Description: "高程异常与大地水准面模型"},
	{Name: "tile", Title: "瓦片金字塔", Description: "瓦片切分、金字塔与离线地图"},
}

// CapabilityCatalog 是内置能力目录。
var CapabilityCatalog = []struct {
	Name  string
	Title string
}{
	{"cap-coord-transform", "坐标变换能力"},
	{"cap-raster-codec", "栅格编解码能力"},
	{"cap-vector-io", "矢量读写能力"},
	{"cap-topology-check", "拓扑检查能力"},
	{"cap-3d-engine", "三维引擎能力"},
	{"cap-cloud-sync", "云端同步能力"},
	{"cap-pdf-report", "PDF 报表能力"},
	{"cap-spatial-index", "空间索引能力"},
	{"cap-geojson", "GeoJSON 能力"},
	{"cap-dxf-codec", "DXF 编解码能力"},
	{"cap-tiff-codec", "TIFF 编解码能力"},
	{"cap-postgis", "PostGIS 接入能力"},
	{"cap-wkt-parse", "WKT 解析能力"},
	{"cap-geoid-model", "大地水准面能力"},
	{"cap-tile-pyramid", "瓦片金字塔能力"},
	{"cap-elevation", "高程服务能力"},
}

var FoundationLibs = []struct {
	Name  string
	Title string
}{
	{"lib-runtime", "运行时基础库"},
	{"lib-geo-math", "大地测量数学库"},
	{"lib-proj-core", "投影核心库"},
	{"lib-coord-sys", "坐标系统库"},
	{"lib-raster-io", "栅格读写库"},
	{"lib-tiff-codec", "TIFF 编码库"},
	{"lib-img-process", "影像处理库"},
	{"lib-vector-store", "矢量存储库"},
	{"lib-shp", "Shapefile 库"},
	{"lib-geojson", "GeoJSON 库"},
	{"lib-dxf", "DXF 交换库"},
	{"lib-cad-kernel", "CAD 内核"},
	{"lib-topo-engine", "拓扑引擎"},
	{"lib-spindex", "空间索引库"},
	{"lib-3d-render", "三维渲染库"},
	{"lib-mesh", "网格建模库"},
	{"lib-cloud-client", "云客户端"},
	{"lib-oss", "对象存储库"},
	{"lib-report-engine", "报表引擎"},
	{"lib-pdf", "PDF 输出库"},
	{"lib-db-layer", "数据库访问层"},
	{"lib-postgis-driver", "PostGIS 驱动"},
	{"lib-net", "网络通信库"},
	{"lib-auth", "认证授权库"},
	{"lib-log", "日志库"},
	{"lib-config", "配置库"},
	{"lib-crypto", "加密库"},
	{"lib-json", "JSON 库"},
	{"lib-xml", "XML 库"},
	{"lib-cli-frame", "命令行框架"},
	{"lib-ui-kit", "界面组件库"},
	{"lib-map-canvas", "地图画布"},
	{"lib-print-engine", "打印引擎"},
	{"lib-gps-nmea", "GPS/NMEA 库"},
	{"lib-geoid-model", "大地水准面模型"},
	{"lib-tile-pyramid", "瓦片金字塔库"},
	{"lib-elevation", "高程库"},
}

var FlagshipTools = []struct {
	Name  string
	Title string
}{
	{"cs-cass-reader", "CASS 数据读取工具"},
	{"cs-ortho-maker", "正射影像生成工具"},
	{"cs-topo-editor", "拓扑编辑工具"},
	{"cs-level-adjust", "水准平差工具"},
	{"cs-coord-convert", "坐标转换工具"},
	{"cs-map-print", "地图打印工具"},
	{"cs-batch-import", "批量数据导入工具"},
	{"cs-cloud-upload", "云端数据上传工具"},
	{"cs-3d-modeler", "三维建模工具"},
	{"cs-report-gen", "测绘报表生成工具"},
	{"cs-cross-section", "断面测量工具"},
	{"cs-route-design", "线路设计工具"},
}

const RandomToolCount = 120

// ---------- 基础辅助 ----------

// rndVersions 生成 n 个严格递增的语义版本字符串。
func rndVersions(rng *rand.Rand, n, baseMajor int) []string {
	out := make([]string, 0, n)
	maj, minr, pat := baseMajor, rng.Intn(4), rng.Intn(6)
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%d.%d.%d", maj, minr, pat))
		pat += 1 + rng.Intn(4)
		if pat >= 10 {
			pat -= 10
			minr++
		}
		if minr >= 12 {
			minr = 0
			maj++
		}
		if maj > 9 {
			maj = 9
		}
	}
	return out
}

func vmeta(ver string, deps []repo.Dependency, confs []repo.Conflict, provs []repo.Provide, summary string) repo.VersionMeta {
	return repo.VersionMeta{
		Version:      ver,
		Summary:      summary,
		Dependencies: deps,
		Conflicts:    confs,
		Provides:     provs,
	}
}

func pkgWith(name, title, kind string, versions []repo.VersionMeta) *repo.Package {
	return &repo.Package{Name: name, Title: title, Kind: kind, Versions: versions}
}

// rangeIncludingNewest 生成一个保证匹配目标最新版本的范围字符串。
func rangeIncludingNewest(rng *rand.Rand, views []*repo.VersionView) string {
	m := len(views)
	newest := views[m-1].Sem
	switch rng.Intn(100) {
	case 0, 1, 2, 3, 4, 5, 6, 7: // 8% 精确钉到最新
		return "=" + newest.String()
	case 8, 9, 10, 11: // 4% 通配
		if rng.Intn(2) == 0 {
			return "*"
		}
		return fmt.Sprintf("%d.*", newest.Major)
	case 12, 13, 14, 15, 16, 17, 18, 19, 20, 21: // 10% caret 锚定最新同主版本的较早版本
		anchorIdx := 0
		for i := m - 1; i >= 0; i-- {
			if views[i].Sem.Major == newest.Major {
				anchorIdx = i
				break
			}
		}
		if anchorIdx < m-1 && rng.Intn(2) == 0 {
			// 取同主版本内某个更早版本做锚
			anchorIdx = anchorIdx + rng.Intn(maxInt(1, m-1-anchorIdx))
		}
		return "^" + views[anchorIdx].Sem.String()
	case 22, 23, 24, 25: // 4% tilde
		anchorIdx := m - 1
		for i := m - 1; i >= 0; i-- {
			if views[i].Sem.Major == newest.Major && views[i].Sem.Minor == newest.Minor {
				anchorIdx = i
			} else if views[i].Sem.Major != newest.Major || views[i].Sem.Minor != newest.Minor {
				break
			}
		}
		return "~" + views[anchorIdx].Sem.String()
	default: // 其余：>=锚点,<下一主版本.0.0 或纯 >=
		ai := rng.Intn(m)
		// 偏向较新的锚点
		if rng.Intn(2) == 0 {
			ai = m - 1 - rng.Intn(minInt(4, m))
		}
		anchor := views[ai].Sem
		if rng.Intn(2) == 0 {
			upperMajor := newest.Major + 1
			return fmt.Sprintf(">=%s,<%d.0.0", anchor.String(), upperMajor)
		}
		return ">=" + anchor.String()
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// conflictRangeOld 生成只匹配目标较旧版本、必然排除最新版的冲突范围。
func conflictRangeOld(rng *rand.Rand, views []*repo.VersionView) string {
	m := len(views)
	k := 1 + rng.Intn(maxInt(1, m/3))
	if k >= m {
		k = m / 2
	}
	if k <= 0 {
		return "<" + views[0].Sem.String()
	}
	return "<" + views[k].Sem.String()
}

// rootRange 生成包含根包最新版本的请求范围。
func rootRange(rng *rand.Rand, views []*repo.VersionView) string {
	m := len(views)
	newest := views[m-1].Sem
	switch rng.Intn(100) {
	case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14: // 15% 精确最新
		return "=" + newest.String()
	case 15, 16, 17, 18, 19, 20, 21, 22, 23, 24: // 10% caret 最新
		return "^" + newest.String()
	case 25, 26, 27, 28, 29: // 5% tilde
		return "~" + fmt.Sprintf("%d.%d.%d", newest.Major, newest.Minor, 0)
	case 30, 31, 32, 33, 34, 35, 36, 37, 38, 39: // 10% 宽 >=主版本.0.0
		return fmt.Sprintf(">=%d.0.0", newest.Major)
	default: // 其余：>= 较新的某个版本
		back := rng.Intn(minInt(4, m))
		idx := m - 1 - back
		return ">=" + views[idx].Sem.String()
	}
}

// capRangeIncludingNewest 为能力依赖生成包含最新能力版本的范围。
func capRangeIncludingNewest(rng *rand.Rand, offers []repo.ProviderOffer) string {
	if len(offers) == 0 {
		return ">=1.0.0"
	}
	// offers 已按 CapSem 降序，第一个即最新能力版本。
	newest := offers[0].CapSem
	switch rng.Intn(3) {
	case 0:
		return "^" + newest.String()
	case 1:
		return ">=" + newest.String()
	default:
		return fmt.Sprintf(">=%s,<%d.0.0", newest.String(), newest.Major+1)
	}
}

// ---------- 大仓库生成 ----------

// GenerateBig 生成固定种子的大仓库与全部请求（随机请求 + 埋点请求）。
func GenerateBig(opt Options) (*repo.Repo, []Case) {
	rng := rand.New(rand.NewSource(opt.Seed))
	r := &repo.Repo{
		Format:   repo.FormatVersion,
		Seed:     opt.Seed,
		Title:    "测绘院工具包仓库（自测生成，固定种子）",
		Features: append([]repo.Feature(nil), FeatureCatalog...),
	}

	// 1) 基础库。
	foundationNames := make([]string, 0, len(FoundationLibs))
	for _, f := range FoundationLibs {
		foundationNames = append(foundationNames, f.Name)
		n := 24 + rng.Intn(20) // 24-43 个版本
		vers := rndVersions(rng, n, rng.Intn(2))
		vms := make([]repo.VersionMeta, 0, n)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, f.Title+" "+v))
		}
		r.Packages = append(r.Packages, pkgWith(f.Name, f.Title, "lib", vms))
	}

	// 2) 旗舰工具。
	flagNames := make([]string, 0, len(FlagshipTools))
	for _, t := range FlagshipTools {
		flagNames = append(flagNames, t.Name)
		n := 10 + rng.Intn(18)
		vers := rndVersions(rng, n, 1)
		vms := make([]repo.VersionMeta, 0, n)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, t.Title+" "+v))
		}
		r.Packages = append(r.Packages, pkgWith(t.Name, t.Title, "tool", vms))
	}

	// 3) 随机工具。
	toolNames := make([]string, 0, RandomToolCount)
	for i := 0; i < RandomToolCount; i++ {
		name := fmt.Sprintf("tool-survey-%04d", i+1)
		toolNames = append(toolNames, name)
		n := 12 + rng.Intn(22)
		vers := rndVersions(rng, n, 1)
		vms := make([]repo.VersionMeta, 0, n)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, fmt.Sprintf("测绘工具 %04d 版本 %s", i+1, v)))
		}
		r.Packages = append(r.Packages, pkgWith(name, fmt.Sprintf("测绘工具 %04d", i+1), "tool", vms))
	}

	// 4) 能力提供方包（每个能力 2-4 个提供方，版本与能力版本对齐）。
	var capProviderPkgs []string
	capProviders := map[string][]string{}
	for _, cap := range CapabilityCatalog {
		k := 2 + rng.Intn(3)
		slug := strings.TrimPrefix(cap.Name, "cap-")
		for j := 0; j < k; j++ {
			name := fmt.Sprintf("prov-%s-%c", slug, 'a'+j)
			capProviderPkgs = append(capProviderPkgs, name)
			capProviders[cap.Name] = append(capProviders[cap.Name], name)
			n := 10 + rng.Intn(16)
			vers := rndVersions(rng, n, 1)
			vms := make([]repo.VersionMeta, 0, n)
			for _, v := range vers {
				vms = append(vms, vmeta(v, nil, nil,
					[]repo.Provide{{Name: cap.Name, Version: v}},
					fmt.Sprintf("%s 的提供方 %s@%s", cap.Title, name, v)))
			}
			r.Packages = append(r.Packages, pkgWith(name, cap.Title+"-实现"+string(rune('A'+j)), "provider", vms))
		}
	}

	// 5) 埋点场景包与请求。
	scen := buildScenarios(rng, opt.NumScenarios)
	plantedCases := []Case{}
	for _, sc := range scen {
		r.Packages = append(r.Packages, sc.Packages...)
		plantedCases = append(plantedCases, sc.Cases...)
	}

	// 6) 海量普通库包，补齐到目标数量。
	coreCount := len(r.Packages)
	bulkCount := opt.NumPackages - coreCount
	if bulkCount < 0 {
		bulkCount = 0
	}
	bulkNames := make([]string, 0, bulkCount)
	for i := 0; i < bulkCount; i++ {
		name := fmt.Sprintf("pkg-%06d", i+1)
		bulkNames = append(bulkNames, name)
		n := 16 + rng.Intn(25) // 16-40 个版本
		baseMajor := rng.Intn(3)
		vers := rndVersions(rng, n, baseMajor)
		vms := make([]repo.VersionMeta, 0, n)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, fmt.Sprintf("内部库 %s", name)))
		}
		r.Packages = append(r.Packages, pkgWith(name, fmt.Sprintf("内部数据处理库 %06d", i+1), "lib", vms))
	}

	if err := repo.BuildIndex(r); err != nil {
		panic(err)
	}

	// 7) 第二遍：为所有非埋点包填充随机依赖/冲突（范围保证含目标最新版）。
	fillRandomEdges(rng, r, foundationNames, flagNames, toolNames, bulkNames, capProviders)

	if err := repo.BuildIndex(r); err != nil {
		panic(err)
	}

	// 8) 生成随机请求。
	randomCases := genRandomRequests(rng, r, opt.NumRandomRequests, flagNames, toolNames, foundationNames, bulkNames)

	cases := make([]Case, 0, len(randomCases)+len(plantedCases))
	cases = append(cases, randomCases...)
	cases = append(cases, plantedCases...)
	// 统一编号（保持随机在前、埋点在后，编号稳定）。
	for i := range cases {
		if cases[i].ID == "" {
			cases[i].ID = fmt.Sprintf("req-%06d", i+1)
		}
	}
	return r, cases
}

// fillRandomEdges 为普通包版本随机生成依赖、特性门控与背景冲突。
func fillRandomEdges(rng *rand.Rand, r *repo.Repo, foundationNames, flagNames, toolNames, bulkNames []string, capProviders map[string][]string) {
	capNames := make([]string, 0, len(CapabilityCatalog))
	for _, c := range CapabilityCatalog {
		capNames = append(capNames, c.Name)
	}
	featNames := make([]string, 0, len(FeatureCatalog))
	for _, f := range FeatureCatalog {
		featNames = append(featNames, f.Name)
	}

	pickFeature := func() string { return featNames[rng.Intn(len(featNames))] }

	for _, p := range r.Packages {
		if strings.HasPrefix(p.Name, "plant-") {
			continue // 埋点包的约束是显式构造的，不再加随机边
		}
		views := r.Sorted[p.Name]
		for vi, vv := range views {
			vm := vv.Meta
			edgeN := 0
			switch p.Kind {
			case "tool":
				edgeN = 3 + rng.Intn(4) // 3-6：工具是真实根，依赖较丰富
			case "provider":
				edgeN = 1 + rng.Intn(3) // 1-3
			case "lib":
				if strings.HasPrefix(p.Name, "lib-") {
					edgeN = 2 + rng.Intn(4) // 基础库 2-5
				} else {
					// 海量普通内部库多为叶子/小库：0-2 条边，
					// 使大仓库的请求闭包保持在真实工具量级（几十~几百包）。
					edgeN = rng.Intn(3)
				}
			default:
				edgeN = rng.Intn(3)
			}
			// 去重目标，避免同一版本重复声明同名依赖。
			seenTarget := map[string]bool{}
			for e := 0; e < edgeN; e++ {
				var target, rngStr string
				isCap := false
				roll := rng.Intn(100)
				switch {
				case roll < 18 && len(capNames) > 0:
					isCap = true
					target = capNames[rng.Intn(len(capNames))]
					offers := r.Providers[target]
					rngStr = capRangeIncludingNewest(rng, offers)
				case roll < 48 && len(foundationNames) > 0:
					target = foundationNames[rng.Intn(len(foundationNames))]
					rngStr = rangeIncludingNewest(rng, r.Sorted[target])
				default:
					if len(bulkNames) == 0 {
						target = foundationNames[rng.Intn(len(foundationNames))]
						rngStr = rangeIncludingNewest(rng, r.Sorted[target])
					} else {
						// 强指数偏置选较早的 bulk 包，形成局部化、大致向低编号收敛的图，
						// 避免单个请求闭包扩散到上万包。
						idx := int(math.Pow(rng.Float64(), 3.0) * float64(len(bulkNames)))
						if idx >= len(bulkNames) {
							idx = len(bulkNames) - 1
						}
						target = bulkNames[idx]
						rngStr = rangeIncludingNewest(rng, r.Sorted[target])
					}
				}
				if seenTarget[target] {
					continue
				}
				seenTarget[target] = true
				dep := repo.Dependency{Name: target, Range: rngStr}
				if rng.Intn(100) < 22 { // 22% 为特性门控的可选依赖
					dep.Optional = true
					dep.Feature = pickFeature()
				}
				vm.Dependencies = append(vm.Dependencies, dep)
				_ = isCap
			}

			// 背景冲突：仅挂在非最新版本上，且范围排除目标最新版。
			if vi < len(views)-1 && rng.Intn(1000) < 18 { // ~1.8%
				var target string
				if rng.Intn(2) == 0 && len(foundationNames) > 0 {
					target = foundationNames[rng.Intn(len(foundationNames))]
				} else if len(bulkNames) > 0 {
					target = bulkNames[rng.Intn(len(bulkNames))]
				}
				if target != "" && target != p.Name {
					cr := conflictRangeOld(rng, r.Sorted[target])
					vm.Conflicts = append(vm.Conflicts, repo.Conflict{
						Name: target, Range: cr,
						Reason: "历史版本线之间的已知不兼容",
					})
				}
			}
		}
	}
}

// genRandomRequests 生成随机安装请求。
func genRandomRequests(rng *rand.Rand, r *repo.Repo, n int, flagNames, toolNames, foundationNames, bulkNames []string) []Case {
	featureNames := make([]string, 0, len(FeatureCatalog))
	for _, f := range FeatureCatalog {
		featureNames = append(featureNames, f.Name)
	}
	out := make([]Case, 0, n)
	for i := 0; i < n; i++ {
		var roots []solver.RootReq
		rootCount := 1
		if rng.Intn(100) < 18 {
			rootCount = 2 + rng.Intn(2) // 18% 多根请求
		}
		used := map[string]bool{}
		for k := 0; k < rootCount; k++ {
			var name string
			roll := rng.Intn(100)
			switch {
			case roll < 50:
				name = flagNames[rng.Intn(len(flagNames))]
			case roll < 88:
				name = toolNames[rng.Intn(len(toolNames))]
			default:
				name = bulkNames[rng.Intn(len(bulkNames))]
			}
			if used[name] {
				k--
				if k < 0 {
					break
				}
				continue
			}
			used[name] = true
			views := r.Sorted[name]
			roots = append(roots, solver.RootReq{Name: name, Range: rootRange(rng, views)})
		}

		// 随机启用 0-4 个特性。
		var feats []string
		nf := rng.Intn(5)
		perm := rng.Perm(len(featureNames))
		for k := 0; k < nf && k < len(perm); k++ {
			feats = append(feats, featureNames[perm[k]])
		}

		req := solver.Request{Roots: roots, Features: feats}
		tags := []string{"random"}
		// 锁：约 14% 请求带锁。
		if rng.Intn(100) < 14 {
			lockTarget := ""
			if rng.Intn(2) == 0 && len(foundationNames) > 0 {
				lockTarget = foundationNames[rng.Intn(len(foundationNames))]
			} else {
				lockTarget = roots[rng.Intn(len(roots))].Name
			}
			views := r.Sorted[lockTarget]
			var ver string
			if rng.Intn(100) < 62 {
				ver = views[len(views)-1].Meta.Version // 锁最新：恒可满足
				tags = append(tags, "lock-newest")
			} else {
				idx := rng.Intn(len(views)) // 锁任意旧版：可能制造真实矛盾
				ver = views[idx].Meta.Version
				tags = append(tags, "lock-old-random")
			}
			req.Locks = map[string]string{lockTarget: ver}
		}
		out = append(out, Case{ID: fmt.Sprintf("rand-%06d", i+1), Request: req, Tags: tags})
	}
	return out
}

// GenerateUpdate 基于旧仓库生成“元数据更新后”的新快照（固定种子）。
// 更新内容：为一批包发布新版本（带随机依赖）、新增一批包、少量范围收紧与新能力声明。
func GenerateUpdate(old *repo.Repo, seed int64) *repo.Repo {
	data, err := json.Marshal(old)
	if err != nil {
		panic(err)
	}
	r, err := repo.Parse(data)
	if err != nil {
		panic(err)
	}
	r.Seed = seed
	rng := rand.New(rand.NewSource(seed))

	allNames := make([]string, 0, len(r.Packages))
	for _, p := range r.Packages {
		allNames = append(allNames, p.Name)
	}
	foundationNames := []string{}
	bulkNames := []string{}
	for _, p := range r.Packages {
		if strings.HasPrefix(p.Name, "lib-") && len(p.Name) < 24 {
			foundationNames = append(foundationNames, p.Name)
		}
		if strings.HasPrefix(p.Name, "pkg-") {
			bulkNames = append(bulkNames, p.Name)
		}
	}

	// 1) 给约 6% 的包发布新版本。
	targets := rng.Perm(len(r.Packages))
	bumpN := len(r.Packages) / 16
	if bumpN < 40 {
		bumpN = 40
	}
	if bumpN > len(targets) {
		bumpN = len(targets)
	}
	for bi := 0; bi < bumpN; bi++ {
		p := r.Packages[targets[bi]]
		if strings.HasPrefix(p.Name, "plant-") {
			continue
		}
		last := r.Sorted[p.Name][len(r.Sorted[p.Name])-1].Sem
		nv := fmt.Sprintf("%d.%d.%d", last.Major, last.Minor+1, 0)
		if rng.Intn(3) == 0 {
			nv = fmt.Sprintf("%d.%d.%d", last.Major+1, 0, 0)
		}
		vm := repo.VersionMeta{Version: nv, Summary: fmt.Sprintf("%s 元数据更新发布 %s", p.Title, nv)}
		edgeN := 2 + rng.Intn(3)
		for e := 0; e < edgeN; e++ {
			target := allNames[rng.Intn(len(allNames))]
			if target == p.Name || !r.IsPackage(target) {
				continue
			}
			vm.Dependencies = append(vm.Dependencies, repo.Dependency{
				Name: target, Range: rangeIncludingNewest(rng, r.Sorted[target]),
			})
		}
		p.Versions = append(p.Versions, vm)
	}

	// 2) 新增 30 个包。
	for i := 0; i < 30; i++ {
		name := fmt.Sprintf("pkg-upd-%06d", i+1)
		n := 8 + rng.Intn(12)
		vers := rndVersions(rng, n, 1)
		vms := make([]repo.VersionMeta, 0, n)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, fmt.Sprintf("元数据更新新增库 %s", name)))
		}
		r.Packages = append(r.Packages, pkgWith(name, fmt.Sprintf("更新新增库 %06d", i+1), "lib", vms))
		bulkNames = append(bulkNames, name)
	}

	// 3) 少量范围收紧：挑 12 个最新版本的依赖，把范围改成更窄的区间。
	tightened := 0
	for _, p := range r.Packages {
		if tightened >= 12 {
			break
		}
		if strings.HasPrefix(p.Name, "plant-") || len(p.Versions) == 0 {
			continue
		}
		latest := &p.Versions[len(p.Versions)-1]
		for di := range latest.Dependencies {
			d := &latest.Dependencies[di]
			if r.IsPackage(d.Name) && rng.Intn(3) == 0 {
				views := r.Sorted[d.Name]
				if len(views) >= 3 {
					lo := views[len(views)-2].Sem
					hi := views[len(views)-1].Sem
					d.Range = fmt.Sprintf(">=%s,<%d.0.0", lo.String(), hi.Major+1)
					tightened++
					break
				}
			}
		}
	}

	if err := repo.BuildIndex(r); err != nil {
		panic(err)
	}
	return r
}

// ---------- 小规模穷举集 ----------

// GenerateSmallSuite 生成若干自带小仓库的用例（含随机小图与埋点场景）。
func GenerateSmallSuite(seed int64, count int) []SmallCase {
	var out []SmallCase
	id := 0
	// 一半用例来自埋点场景（仓库小、矛盾确定）。
	scen := buildScenarios(rand.New(rand.NewSource(seed+1)), count/2+4)
	for _, sc := range scen {
		repo0 := &repo.Repo{Format: repo.FormatVersion, Seed: seed, Features: append([]repo.Feature(nil), FeatureCatalog...)}
		repo0.Packages = append(repo0.Packages, sc.Packages...)
		if err := repo.BuildIndex(repo0); err != nil {
			panic(err)
		}
		for _, cs := range sc.Cases {
			id++
			expect := cs.Planted != nil && cs.Planted.ExpectOK
			out = append(out, SmallCase{
				ID: fmt.Sprintf("small-%06d", id), Repo: repo0, Request: cs.Request,
				Tags: append([]string{"small-planted"}, cs.Tags...), ExpectOK: expect,
			})
		}
	}
	// 另一半是纯随机小仓库 + 随机请求。
	rng := rand.New(rand.NewSource(seed + 999))
	for i := 0; i < count; i++ {
		sr := genMiniRandomRepo(rng, fmt.Sprintf("mini-%d", i))
		reqs := genMiniRequests(rng, sr)
		for j, req := range reqs {
			id++
			out = append(out, SmallCase{
				ID: fmt.Sprintf("small-%06d", id), Repo: sr, Request: req,
				Tags: []string{"small-random", fmt.Sprintf("req%d", j)}, ExpectOK: false, // 期望由穷举 oracle 判定
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func genMiniRandomRepo(rng *rand.Rand, prefix string) *repo.Repo {
	r := &repo.Repo{Format: repo.FormatVersion, Seed: rng.Int63()}
	nPkg := 5 + rng.Intn(4) // 5-8
	names := make([]string, nPkg)
	for i := 0; i < nPkg; i++ {
		names[i] = fmt.Sprintf("%s-p%d", prefix, i)
		nVer := 2 + rng.Intn(3) // 2-4
		vers := rndVersions(rng, nVer, rng.Intn(2))
		vms := make([]repo.VersionMeta, 0, nVer)
		for _, v := range vers {
			vms = append(vms, vmeta(v, nil, nil, nil, "mini"))
		}
		r.Packages = append(r.Packages, pkgWith(names[i], names[i], "lib", vms))
	}
	if err := repo.BuildIndex(r); err != nil {
		panic(err)
	}
	// 随机边：每个版本 1-3 条，目标只选本小仓库内的包。
	for _, p := range r.Packages {
		views := r.Sorted[p.Name]
		for _, vv := range views {
			vm := vv.Meta
			en := 1 + rng.Intn(3)
			seen := map[string]bool{}
			for e := 0; e < en; e++ {
				target := names[rng.Intn(nPkg)]
				if target == p.Name || seen[target] {
					continue
				}
				seen[target] = true
				vm.Dependencies = append(vm.Dependencies, repo.Dependency{
					Name: target, Range: rangeIncludingNewest(rng, r.Sorted[target]),
				})
				if rng.Intn(100) < 25 {
					vm.Dependencies[len(vm.Dependencies)-1].Feature = FeatureCatalog[rng.Intn(len(FeatureCatalog))].Name
					vm.Dependencies[len(vm.Dependencies)-1].Optional = true
				}
			}
			if rng.Intn(100) < 10 && len(views) > 1 {
				target := names[rng.Intn(nPkg)]
				if target != p.Name {
					vm.Conflicts = append(vm.Conflicts, repo.Conflict{Name: target, Range: conflictRangeOld(rng, r.Sorted[target])})
				}
			}
		}
	}
	if err := repo.BuildIndex(r); err != nil {
		panic(err)
	}
	return r
}

func genMiniRequests(rng *rand.Rand, r *repo.Repo) []solver.Request {
	var reqs []solver.Request
	n := 2 + rng.Intn(3)
	names := make([]string, 0, len(r.Packages))
	for _, p := range r.Packages {
		names = append(names, p.Name)
	}
	for i := 0; i < n; i++ {
		name := names[rng.Intn(len(names))]
		views := r.Sorted[name]
		req := solver.Request{Roots: []solver.RootReq{{Name: name, Range: rootRange(rng, views)}}}
		if rng.Intn(2) == 0 {
			fs := []string{}
			for k := 0; k < rng.Intn(3); k++ {
				fs = append(fs, FeatureCatalog[rng.Intn(len(FeatureCatalog))].Name)
			}
			req.Features = fs
		}
		reqs = append(reqs, req)
	}
	return reqs
}
