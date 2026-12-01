// Package repo 定义包仓库元数据格式、加载与索引。
//
// 仓库是一个 JSON 文档：若干包，每个包有若干版本；每个版本可以声明
// 依赖（含版本范围、可选/特性门控）、冲突声明、以及提供的能力（provides）。
package repo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"depsolver/internal/semver"
)

// FormatVersion 是元数据格式标识。
const FormatVersion = "depsolver-repo/v1"

// Dependency 是一条依赖声明。
type Dependency struct {
	Name     string `json:"name"`               // 目标包名或能力名
	Range    string `json:"range"`              // 版本范围（针对目标版本或能力版本）
	Optional bool   `json:"optional,omitempty"` // 是否可选
	Feature  string `json:"feature,omitempty"`  // 非空时仅在请求启用该特性时生效
	Note     string `json:"note,omitempty"`     // 人类可读说明
}

// Conflict 是一条冲突声明：当前包版本不能与 Name 的、满足 Range 的版本同时安装。
type Conflict struct {
	Name   string `json:"name"`
	Range  string `json:"range"`
	Reason string `json:"reason,omitempty"`
}

// Provide 声明当前包版本提供某个能力，Version 是该能力自身的版本。
type Provide struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Feature 是仓库中可被用户启用的功能特性目录。
type Feature struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// VersionMeta 是一个包版本的原始元数据。
type VersionMeta struct {
	Version      string       `json:"version"`
	Published    string       `json:"published,omitempty"`
	Summary      string       `json:"summary,omitempty"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Conflicts    []Conflict   `json:"conflicts,omitempty"`
	Provides     []Provide    `json:"provides,omitempty"`
}

// Package 是一个包及其全部版本。
type Package struct {
	Name        string        `json:"name"`
	Title       string        `json:"title,omitempty"`
	Description string        `json:"description,omitempty"`
	Kind        string        `json:"kind,omitempty"` // tool / lib / provider
	Versions    []VersionMeta `json:"versions"`
}

// Repo 是仓库元数据文档。
type Repo struct {
	Format   string    `json:"format"`
	Seed     int64     `json:"seed,omitempty"`
	Title    string    `json:"title,omitempty"`
	Features []Feature `json:"features,omitempty"`
	Packages []*Package `json:"packages"`

	// 以下为加载后建立的索引（不参与 JSON 序列化）。
	PkgByName map[string]*Package `json:"-"`
	// Sorted 按版本语义升序排列的版本视图，Sorted[pkgName][idx] 与版本下标一一对应。
	Sorted map[string][]*VersionView `json:"-"`
	// Providers 能力名 -> 提供方报价（已按确定性规则排序）。
	Providers map[string][]ProviderOffer `json:"-"`
	// FeatureSet 特性名集合。
	FeatureSet map[string]bool `json:"-"`
}

// VersionView 把原始版本元数据与解析后的版本号绑定。
type VersionView struct {
	Meta *VersionMeta
	Sem  semver.Version
}

// ProviderOffer 是某个能力的一个可选中报价：由 Pkg 的 VIdx 版本提供 CapName@CapSem。
type ProviderOffer struct {
	CapName string
	Pkg     string
	VIdx    int // 在 Repo.Sorted[Pkg] 中的下标
	CapRaw  string
	CapSem  semver.Version
}

// Load 从 JSON 文件加载并建立索引。
func Load(path string) (*Repo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取仓库文件 %s: %w", path, err)
	}
	r, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("解析仓库文件 %s: %w", path, err)
	}
	return r, nil
}

// Parse 解析仓库 JSON 并建立索引。
func Parse(data []byte) (*Repo, error) {
	var r Repo
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("仓库 JSON 解析失败: %w", err)
	}
	if err := BuildIndex(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

// BuildIndex 为已解码/手工构造的仓库建立查找索引并校验元数据。
func BuildIndex(r *Repo) error {
	if len(r.Packages) == 0 {
		return fmt.Errorf("仓库中没有任何包")
	}
	r.PkgByName = make(map[string]*Package, len(r.Packages))
	r.Sorted = make(map[string][]*VersionView, len(r.Packages))
	r.Providers = make(map[string][]ProviderOffer)
	r.FeatureSet = make(map[string]bool, len(r.Features))
	for _, f := range r.Features {
		r.FeatureSet[f.Name] = true
	}

	for _, p := range r.Packages {
		if p.Name == "" {
			return fmt.Errorf("存在没有名字的包")
		}
		if _, dup := r.PkgByName[p.Name]; dup {
			return fmt.Errorf("包名重复: %s", p.Name)
		}
		r.PkgByName[p.Name] = p
		if len(p.Versions) == 0 {
			return fmt.Errorf("包 %s 没有版本", p.Name)
		}
		views := make([]*VersionView, 0, len(p.Versions))
		seenVer := make(map[string]bool)
		for i := range p.Versions {
			vm := &p.Versions[i]
			sem, err := semver.Parse(vm.Version)
			if err != nil {
				return fmt.Errorf("包 %s 的版本 %q 非法: %w", p.Name, vm.Version, err)
			}
			key := sem.String()
			if seenVer[key] {
				return fmt.Errorf("包 %s 存在重复版本 %s", p.Name, key)
			}
			seenVer[key] = true
			views = append(views, &VersionView{Meta: vm, Sem: sem})
			// 收集特性目录中未声明的特性名（来自依赖），便于 UI 展示。
			for _, d := range vm.Dependencies {
				if d.Feature != "" {
					r.FeatureSet[d.Feature] = true
				}
			}
		}
		sort.SliceStable(views, func(i, j int) bool {
			return views[i].Sem.Compare(views[j].Sem) < 0
		})
		r.Sorted[p.Name] = views

		for idx, vv := range views {
			for _, prov := range vv.Meta.Provides {
				capSem, err := semver.Parse(prov.Version)
				if err != nil {
					return fmt.Errorf("包 %s@%s 提供的能力 %s 版本 %q 非法: %w",
						p.Name, vv.Meta.Version, prov.Name, prov.Version, err)
				}
				r.Providers[prov.Name] = append(r.Providers[prov.Name], ProviderOffer{
					CapName: prov.Name,
					Pkg:     p.Name,
					VIdx:    idx,
					CapRaw:  prov.Version,
					CapSem:  capSem,
				})
			}
		}
	}

	// 能力报价排序：能力版本降序（新能力版本优先），再按提供包名升序、版本下标降序，
	// 保证求解与检查在并列时选择规则完全确定。
	for cap, offers := range r.Providers {
		sort.SliceStable(offers, func(i, j int) bool {
			a, b := offers[i], offers[j]
			if c := a.CapSem.Compare(b.CapSem); c != 0 {
				return c > 0
			}
			if a.Pkg != b.Pkg {
				return a.Pkg < b.Pkg
			}
			return a.VIdx > b.VIdx
		})
		r.Providers[cap] = offers
	}

	// 校验所有范围字符串可解析（提前暴露元数据错误）。
	for _, p := range r.Packages {
		for _, vv := range r.Sorted[p.Name] {
			for _, d := range vv.Meta.Dependencies {
				if d.Name == "" {
					return fmt.Errorf("包 %s@%s 存在没有目标名的依赖", p.Name, vv.Meta.Version)
				}
				if _, err := semver.ParseRange(d.Range); err != nil {
					return fmt.Errorf("包 %s@%s 的依赖 %s 范围 %q 非法: %w",
						p.Name, vv.Meta.Version, d.Name, d.Range, err)
				}
			}
			for _, c := range vv.Meta.Conflicts {
				if c.Name == "" {
					return fmt.Errorf("包 %s@%s 存在没有目标名的冲突声明", p.Name, vv.Meta.Version)
				}
				if _, err := semver.ParseRange(c.Range); err != nil {
					return fmt.Errorf("包 %s@%s 的冲突 %s 范围 %q 非法: %w",
						p.Name, vv.Meta.Version, c.Name, c.Range, err)
				}
			}
			for _, pr := range vv.Meta.Provides {
				if pr.Name == "" {
					return fmt.Errorf("包 %s@%s 存在没有能力名的 provides 声明", p.Name, vv.Meta.Version)
				}
			}
		}
	}
	return nil
}

// PackageCount 返回包数量。
func (r *Repo) PackageCount() int { return len(r.Packages) }

// VersionCount 返回全部版本节点数量。
func (r *Repo) VersionCount() int {
	n := 0
	for _, p := range r.Packages {
		n += len(p.Versions)
	}
	return n
}

// DependencyCount 返回依赖声明总数。
func (r *Repo) DependencyCount() int {
	n := 0
	for _, p := range r.Packages {
		for _, v := range p.Versions {
			n += len(v.Dependencies)
		}
	}
	return n
}

// IsPackage 判断名字是否是真实包（否则可能是能力名）。
func (r *Repo) IsPackage(name string) bool {
	_, ok := r.PkgByName[name]
	return ok
}

// FindVersionIndex 按原始版本字符串（或规范化形式）查找版本下标。
func (r *Repo) FindVersionIndex(pkg, raw string) (int, bool) {
	views, ok := r.Sorted[pkg]
	if !ok {
		return -1, false
	}
	wanted, err := semver.Parse(raw)
	if err != nil {
		return -1, false
	}
	for i, vv := range views {
		if vv.Sem.Compare(wanted) == 0 {
			return i, true
		}
	}
	return -1, false
}
