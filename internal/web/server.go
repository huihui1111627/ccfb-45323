// Package web 提供求解器的 HTTP API 与内嵌中文网页。
package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"depsolver/internal/diff"
	"depsolver/internal/explain"
	"depsolver/internal/repo"
	"depsolver/internal/solver"
)

//go:embed static/index.html static/app.js static/styles.css
var staticFS embed.FS

// Config 是服务器配置。
type Config struct {
	Addr          string
	DefaultRepo   string // --repo：默认当前仓库
	BeforeRepo    string // --before：更新前快照（对比默认旧端）
	ReposDir      string // --repos-dir：目录下 *.json 均作为快照
	ExamplesPath  string // --examples：示例请求 JSON
	SelfTestDir   string // --selftest-dir：自测工件目录（summary/report）
}

// SnapshotInfo 描述一个可选仓库快照。
type SnapshotInfo struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Path     string `json:"path"`
	Packages int    `json:"packages"`
	Versions int    `json:"versions"`
	Loaded   bool   `json:"loaded"`
}

// Store 管理多个仓库快照，懒加载并缓存。
type Store struct {
	mu        sync.RWMutex
	defaultID string
	defaultP  string
	beforeP   string
	dir       string
	snaps     []SnapshotInfo
	repos     map[string]*repo.Repo
	paths     map[string]string
}

// NewStore 构建快照存储。
func NewStore(cfg Config) (*Store, error) {
	s := &Store{
		defaultID: "current",
		defaultP:  cfg.DefaultRepo,
		beforeP:   cfg.BeforeRepo,
		dir:       cfg.ReposDir,
		repos:     map[string]*repo.Repo{},
		paths:     map[string]string{},
	}
	if cfg.DefaultRepo != "" {
		if _, err := os.Stat(cfg.DefaultRepo); err != nil {
			return nil, fmt.Errorf("默认仓库不可读: %w", err)
		}
		s.paths["current"] = cfg.DefaultRepo
	}
	if cfg.BeforeRepo != "" {
		if _, err := os.Stat(cfg.BeforeRepo); err != nil {
			return nil, fmt.Errorf("旧快照不可读: %w", err)
		}
		s.paths["before"] = cfg.BeforeRepo
	}
	if cfg.ReposDir != "" {
		entries, err := os.ReadDir(cfg.ReposDir)
		if err != nil {
			return nil, fmt.Errorf("仓库目录不可读: %w", err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			base := strings.ToLower(e.Name())
			// 只把 repo*.json 视为仓库快照，排除 examples/requests/results 等工件。
			if !strings.HasPrefix(base, "repo") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			p := filepath.Join(cfg.ReposDir, e.Name())
			// 避免与 current/before 指向同一文件时重复。
			if samePath(p, cfg.DefaultRepo) || samePath(p, cfg.BeforeRepo) {
				continue
			}
			s.paths[id] = p
		}
	}
	// 立即加载默认仓库（启动即暴露元数据错误）。
	if cfg.DefaultRepo != "" {
		r, err := repo.Load(cfg.DefaultRepo)
		if err != nil {
			return nil, err
		}
		s.repos["current"] = r
	}
	return s, nil
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ai, err1 := filepath.Abs(a)
	bi, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ai == bi
}

// List 返回快照列表（已加载的带规模信息）。
func (s *Store) List() []SnapshotInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []SnapshotInfo{}
	add := func(id, label, p string, r *repo.Repo) {
		info := SnapshotInfo{ID: id, Label: label, Path: p, Loaded: r != nil}
		if r != nil {
			info.Packages = r.PackageCount()
			info.Versions = r.VersionCount()
		}
		out = append(out, info)
	}
	if r, ok := s.repos["current"]; ok {
		add("current", "当前仓库", s.paths["current"], r)
	} else if p, ok := s.paths["current"]; ok {
		add("current", "当前仓库", p, nil)
	}
	if p, ok := s.paths["before"]; ok {
		add("before", "更新前快照", p, s.repos["before"])
	}
	ids := make([]string, 0, len(s.paths))
	for id := range s.paths {
		if id == "current" || id == "before" {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		add(id, id, s.paths[id], s.repos[id])
	}
	return out
}

// Get 按 id 取仓库；空 id 取默认 current。
func (s *Store) Get(id string) (*repo.Repo, error) {
	if id == "" {
		id = "current"
	}
	s.mu.RLock()
	if r, ok := s.repos[id]; ok {
		s.mu.RUnlock()
		return r, nil
	}
	p, ok := s.paths[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("未知仓库快照 %q", id)
	}
	r, err := repo.Load(p)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.repos[id] = r
	s.mu.Unlock()
	return r, nil
}

// Server 持有 HTTP 依赖。
type Server struct {
	cfg   Config
	store *Store
	mux   *http.ServeMux
}

// New 创建服务器。
func New(cfg Config) (*Server, error) {
	st, err := NewStore(cfg)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, store: st, mux: http.NewServeMux()}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	// HTML 以 /static/app.js、/static/styles.css 引用资源。
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(sub))))
	// 根路径提供 index.html（以及 /app.js 等备用路径）。
	s.mux.Handle("GET /", http.FileServer(http.FS(sub)))
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/snapshots", s.handleSnapshots)
	s.mux.HandleFunc("GET /api/features", s.handleFeatures)
	s.mux.HandleFunc("GET /api/packages", s.handlePackages)
	s.mux.HandleFunc("GET /api/package", s.handlePackage)
	s.mux.HandleFunc("POST /api/solve", s.handleSolve)
	s.mux.HandleFunc("POST /api/diff", s.handleDiff)
	s.mux.HandleFunc("GET /api/examples", s.handleExamples)
	s.mux.HandleFunc("GET /api/selftest", s.handleSelfTest)
}

// Handler 返回 http.Handler。
func (s *Server) Handler() http.Handler {
	return logRequests(s.mux)
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "service": "depsolver"})
}

func (s *Server) handleSnapshots(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"snapshots": s.store.List()})
}

func (s *Server) handleFeatures(w http.ResponseWriter, r *http.Request) {
	rid := r.URL.Query().Get("repo")
	rep, err := s.store.Get(rid)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	feats := rep.Features
	if len(feats) == 0 {
		names := make([]string, 0, len(rep.FeatureSet))
		for n := range rep.FeatureSet {
			names = append(names, n)
		}
		sort.Strings(names)
		feats = make([]repo.Feature, 0, len(names))
		for _, n := range names {
			feats = append(feats, repo.Feature{Name: n, Title: n})
		}
	}
	writeJSON(w, 200, map[string]any{"features": feats})
}

func (s *Server) handlePackages(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	rid := r.URL.Query().Get("repo")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, _ := fmt.Sscanf(v, "%d", &limit); n != 1 || limit <= 0 || limit > 2000 {
			limit = 50
		}
	}
	rep, err := s.store.Get(rid)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	type pkgLite struct {
		Name         string   `json:"name"`
		Title        string   `json:"title"`
		Kind         string   `json:"kind"`
		VersionCount int      `json:"version_count"`
		Versions     []string `json:"versions"` // 新版本在前
	}
	var out []pkgLite
	for _, p := range rep.Packages {
		if q != "" && !strings.Contains(strings.ToLower(p.Name), q) &&
			!strings.Contains(strings.ToLower(p.Title), q) {
			continue
		}
		vs := rep.Sorted[p.Name]
		vers := make([]string, 0, len(vs))
		for i := len(vs) - 1; i >= 0; i-- {
			vers = append(vers, vs[i].Meta.Version)
		}
		out = append(out, pkgLite{Name: p.Name, Title: p.Title, Kind: p.Kind, VersionCount: len(p.Versions), Versions: vers})
		if len(out) >= limit {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, 200, map[string]any{"packages": out, "matched": len(out)})
}

func (s *Server) handlePackage(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	rid := r.URL.Query().Get("repo")
	if name == "" {
		writeErr(w, 400, fmt.Errorf("缺少 name 参数"))
		return
	}
	rep, err := s.store.Get(rid)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	p, ok := rep.PkgByName[name]
	if !ok {
		writeErr(w, 404, fmt.Errorf("包 %s 不存在", name))
		return
	}
	// 版本按语义降序返回完整元数据。
	vs := rep.Sorted[name]
	versions := make([]repo.VersionMeta, 0, len(vs))
	for i := len(vs) - 1; i >= 0; i-- {
		versions = append(versions, *vs[i].Meta)
	}
	writeJSON(w, 200, map[string]any{
		"name": p.Name, "title": p.Title, "description": p.Description,
		"kind": p.Kind, "versions": versions,
	})
}

type solveRequest struct {
	Repo    string          `json:"repo"`
	Request solver.Request  `json:"request"`
}

func (s *Server) handleSolve(w http.ResponseWriter, r *http.Request) {
	var req solveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("请求 JSON 解析失败: %w", err))
		return
	}
	rep, err := s.store.Get(req.Repo)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(req.Request.Roots) == 0 {
		writeErr(w, 400, fmt.Errorf("至少需要一个根包"))
		return
	}
	res := solver.Solve(rep, req.Request)
	ex := explain.Build(res.Conflict)
	writeJSON(w, 200, map[string]any{"result": res, "explanation": ex})
}

type diffRequest struct {
	RepoOld string         `json:"repo_old"`
	RepoNew string         `json:"repo_new"`
	Request solver.Request `json:"request"`
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	var req diffRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("请求 JSON 解析失败: %w", err))
		return
	}
	oldID := req.RepoOld
	if oldID == "" {
		if _, err := s.store.Get("before"); err == nil {
			oldID = "before"
		} else {
			oldID = "current"
		}
	}
	newID := req.RepoNew
	if newID == "" {
		newID = "current"
	}
	oldRep, err := s.store.Get(oldID)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	newRep, err := s.store.Get(newID)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	oldRes := solver.Solve(oldRep, req.Request)
	newRes := solver.Solve(newRep, req.Request)
	d := diff.Compare(oldRes, newRes)
	writeJSON(w, 200, map[string]any{
		"diff": d,
		"old":  map[string]any{"result": oldRes, "explanation": explain.Build(oldRes.Conflict)},
		"new":  map[string]any{"result": newRes, "explanation": explain.Build(newRes.Conflict)},
		"old_repo": oldID, "new_repo": newID,
	})
}

func (s *Server) handleExamples(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ExamplesPath == "" {
		writeJSON(w, 200, map[string]any{"examples": []any{}})
		return
	}
	data, err := os.ReadFile(s.cfg.ExamplesPath)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleSelfTest(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SelfTestDir == "" {
		writeJSON(w, 200, map[string]any{"available": false})
		return
	}
	out := map[string]any{"available": true}
	for _, pair := range [][2]string{{"summary.json", "summary"}, {"verification-report.json", "report"}} {
		p := filepath.Join(s.cfg.SelfTestDir, pair[0])
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var v any
		if err := json.Unmarshal(data, &v); err == nil {
			out[pair[1]] = v
		}
	}
	writeJSON(w, 200, out)
}

// ListenAndServe 启动 HTTP 服务。
func (s *Server) ListenAndServe(addr string) error {
	if addr == "" {
		addr = ":8080"
	}
	srv := &http.Server{Addr: addr, Handler: s.Handler()}
	fmt.Printf("依赖求解器网页已启动: http://localhost%s\n", addr)
	return srv.ListenAndServe()
}
