// Command solver 是依赖求解器的命令行入口与网页服务器。
//
// 子命令：
//
//	solve  --repo repo.json --request request.json [--out result.json] [--explain]
//	diff   --old old.json --new new.json --request request.json [--out diff.json]
//	serve  --repo repo.json [--before old.json] [--repos-dir dir] [--addr :8080]
//	             [--examples examples.json] [--selftest-dir data/selftest]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"depsolver/internal/diff"
	"depsolver/internal/explain"
	"depsolver/internal/repo"
	"depsolver/internal/solver"
	"depsolver/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "solve":
		runSolve(os.Args[2:])
	case "diff":
		runDiff(os.Args[2:])
	case "serve":
		runServe(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `用法:
  solver solve  --repo <仓库.json> --request <请求.json> [--out <结果.json>]
  solver diff   --old <旧仓库.json> --new <新仓库.json> --request <请求.json> [--out <diff.json>]
  solver serve  --repo <仓库.json> [--before <旧仓库.json>] [--repos-dir <目录>]
                [--addr :8080] [--examples <示例.json>] [--selftest-dir <目录>]

请求 JSON 格式:
  {"roots":[{"name":"pkg-a","range":">=1.0.0,<2.0.0"}],
   "features":["raster"], "locks":{"lib-x":"1.2.3"}}
`)
}

func loadRequest(path string) (solver.Request, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return solver.Request{}, err
	}
	var req solver.Request
	if err := json.Unmarshal(data, &req); err != nil {
		return solver.Request{}, fmt.Errorf("请求 JSON 解析失败: %w", err)
	}
	return req, nil
}

func runSolve(args []string) {
	fs := flag.NewFlagSet("solve", flag.ExitOnError)
	repoPath := fs.String("repo", "", "仓库元数据 JSON")
	reqPath := fs.String("request", "", "请求 JSON")
	outPath := fs.String("out", "", "结果输出路径（默认 stdout）")
	_ = fs.Parse(args)
	if *repoPath == "" || *reqPath == "" {
		fs.Usage()
		os.Exit(2)
	}
	r, err := repo.Load(*repoPath)
	if err != nil {
		fatal(err)
	}
	req, err := loadRequest(*reqPath)
	if err != nil {
		fatal(err)
	}
	res := solver.Solve(r, req)
	ex := explain.Build(res.Conflict)
	out := map[string]any{"result": res, "explanation": ex}
	data, _ := json.MarshalIndent(out, "", "  ")
	if *outPath != "" {
		if err := os.WriteFile(*outPath, data, 0o644); err != nil {
			fatal(err)
		}
		fmt.Printf("结果已写入 %s（ok=%v 尝试=%d 退回=%d 耗时=%dms）\n",
			*outPath, res.OK, res.Stats.Attempts, res.Stats.Backtracks, res.Stats.DurationMS)
		if !res.OK && ex != nil {
			fmt.Println("\n" + ex.Text)
		}
		return
	}
	fmt.Println(string(data))
	if !res.OK && ex != nil {
		fmt.Fprintln(os.Stderr, "\n"+ex.Text)
	}
}

func runDiff(args []string) {
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	oldPath := fs.String("old", "", "旧快照仓库 JSON")
	newPath := fs.String("new", "", "新快照仓库 JSON")
	reqPath := fs.String("request", "", "请求 JSON")
	outPath := fs.String("out", "", "diff 输出路径")
	_ = fs.Parse(args)
	if *oldPath == "" || *newPath == "" || *reqPath == "" {
		fs.Usage()
		os.Exit(2)
	}
	oldR, err := repo.Load(*oldPath)
	if err != nil {
		fatal(err)
	}
	newR, err := repo.Load(*newPath)
	if err != nil {
		fatal(err)
	}
	req, err := loadRequest(*reqPath)
	if err != nil {
		fatal(err)
	}
	oldRes := solver.Solve(oldR, req)
	newRes := solver.Solve(newR, req)
	d := diff.Compare(oldRes, newRes)
	out := map[string]any{"diff": d, "old": oldRes, "new": newRes}
	data, _ := json.MarshalIndent(out, "", "  ")
	if *outPath != "" {
		if err := os.WriteFile(*outPath, data, 0o644); err != nil {
			fatal(err)
		}
		fmt.Printf("diff 已写入 %s（same=%v statusChanged=%v added=%d removed=%d changed=%d）\n",
			*outPath, d.Same, d.StatusChanged, len(d.Added), len(d.Removed), len(d.Changed))
		return
	}
	fmt.Println(string(data))
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	repoPath := fs.String("repo", "data/demo/repo.json", "默认仓库 JSON")
	beforePath := fs.String("before", "", "更新前快照 JSON（用于对比）")
	reposDir := fs.String("repos-dir", "", "快照目录（目录内 *.json 均可切换）")
	addr := fs.String("addr", ":8080", "监听地址")
	examples := fs.String("examples", "", "示例请求 JSON")
	selftestDir := fs.String("selftest-dir", "", "自测工件目录")
	_ = fs.Parse(args)
	srv, err := web.New(web.Config{
		Addr:         *addr,
		DefaultRepo:  *repoPath,
		BeforeRepo:   *beforePath,
		ReposDir:     *reposDir,
		ExamplesPath: *examples,
		SelfTestDir:  *selftestDir,
	})
	if err != nil {
		fatal(err)
	}
	if err := srv.ListenAndServe(*addr); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
