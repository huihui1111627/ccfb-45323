// Package diff 对比同一请求在两份仓库元数据快照上的求解结果。
package diff

import (
	"sort"

	"depsolver/internal/solver"
)

// PkgVer 标识一个包的某个版本。
type PkgVer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Change 表示同一个包在两次结果中选中的版本发生变化。
type Change struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Diff 是两次求解结果的结构化差异。
type Diff struct {
	OldOK            bool     `json:"old_ok"`
	NewOK            bool     `json:"new_ok"`
	OldStatus        string   `json:"old_status"` // solved | failed
	NewStatus        string   `json:"new_status"`
	StatusChanged    bool     `json:"status_changed"`
	Same             bool     `json:"same"`
	Added            []PkgVer `json:"added"`     // 新结果中多出的包/版本
	Removed          []PkgVer `json:"removed"`    // 旧结果中有、新结果中没有的包
	Changed          []Change `json:"changed"`    // 同包版本变化
	Unchanged        []string `json:"unchanged"`  // 版本不变的包
	OldPackageCount  int      `json:"old_package_count"`
	NewPackageCount  int      `json:"new_package_count"`
	OldAttempts      int64    `json:"old_attempts"`
	NewAttempts      int64    `json:"new_attempts"`
	OldBacktracks    int64    `json:"old_backtracks"`
	NewBacktracks    int64    `json:"new_backtracks"`
	OldDurationMS    int64    `json:"old_duration_ms"`
	NewDurationMS    int64    `json:"new_duration_ms"`
	OldConflictTitle string   `json:"old_conflict_title,omitempty"`
	NewConflictTitle string   `json:"new_conflict_title,omitempty"`
}

func status(r *solver.Result) string {
	if r != nil && r.OK {
		return "solved"
	}
	return "failed"
}

// Compare 比较 oldR（旧快照）与 newR（新快照）的求解结果。
func Compare(oldR, newR *solver.Result) *Diff {
	d := &Diff{
		OldOK:     oldR != nil && oldR.OK,
		NewOK:     newR != nil && newR.OK,
		OldStatus: status(oldR),
		NewStatus: status(newR),
		Added:     []PkgVer{},
		Removed:   []PkgVer{},
		Changed:   []Change{},
		Unchanged: []string{},
	}
	d.StatusChanged = d.OldOK != d.NewOK
	if oldR != nil {
		d.OldAttempts = oldR.Stats.Attempts
		d.OldBacktracks = oldR.Stats.Backtracks
		d.OldDurationMS = oldR.Stats.DurationMS
		if oldR.Conflict != nil {
			d.OldConflictTitle = oldR.Conflict.Title
		}
	}
	if newR != nil {
		d.NewAttempts = newR.Stats.Attempts
		d.NewBacktracks = newR.Stats.Backtracks
		d.NewDurationMS = newR.Stats.DurationMS
		if newR.Conflict != nil {
			d.NewConflictTitle = newR.Conflict.Title
		}
	}

	oldSel := map[string]string{}
	newSel := map[string]string{}
	if d.OldOK {
		for _, p := range oldR.Solution.Packages {
			oldSel[p.Name] = p.Version
		}
		d.OldPackageCount = len(oldSel)
	}
	if d.NewOK {
		for _, p := range newR.Solution.Packages {
			newSel[p.Name] = p.Version
		}
		d.NewPackageCount = len(newSel)
	}

	for name, ov := range oldSel {
		nv, inNew := newSel[name]
		switch {
		case !inNew:
			d.Removed = append(d.Removed, PkgVer{Name: name, Version: ov})
		case nv != ov:
			d.Changed = append(d.Changed, Change{Name: name, From: ov, To: nv})
		default:
			d.Unchanged = append(d.Unchanged, name)
		}
	}
	for name, nv := range newSel {
		if _, inOld := oldSel[name]; !inOld {
			d.Added = append(d.Added, PkgVer{Name: name, Version: nv})
		}
	}
	sortPkgVer(d.Added)
	sortPkgVer(d.Removed)
	sortChange(d.Changed)
	sort.Strings(d.Unchanged)

	d.Same = !d.StatusChanged && len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
	return d
}

func sortPkgVer(s []PkgVer) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].Name != s[j].Name {
			return s[i].Name < s[j].Name
		}
		return s[i].Version < s[j].Version
	})
}

func sortChange(s []Change) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Name < s[j].Name })
}
