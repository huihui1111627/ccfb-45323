// Command genrepo 生成网页演示用的精选仓库快照（v1 + 更新后 v2 + 示例请求）。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"depsolver/internal/gen"
)

func main() {
	out := flag.String("out", "data/demo", "输出目录")
	seed := flag.Int64("seed", 77, "固定种子")
	pkgs := flag.Int("packages", 600, "仓库包数量")
	scens := flag.Int("scenarios", 24, "埋点场景数")
	flag.Parse()

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fatal(err)
	}
	fmt.Printf("[genrepo] 生成演示仓库 seed=%d packages=%d scenarios=%d ...\n", *seed, *pkgs, *scens)
	repo1, cases := gen.GenerateBig(gen.Options{
		Seed: *seed, NumPackages: *pkgs, NumRandomRequests: 0, NumScenarios: *scens,
	})
	writeJSON(filepath.Join(*out, "repo.json"), repo1)
	fmt.Printf("[genrepo] repo.json: %d 包 / %d 版本 / %d 依赖边\n",
		repo1.PackageCount(), repo1.VersionCount(), repo1.DependencyCount())

	repo2 := gen.GenerateUpdate(repo1, *seed+1)
	writeJSON(filepath.Join(*out, "repo-v2.json"), repo2)
	fmt.Printf("[genrepo] repo-v2.json: %d 包 / %d 版本\n", repo2.PackageCount(), repo2.VersionCount())

	examples := gen.SelectExamples(cases)
	ef := gen.ExampleFile{Title: "测绘工具依赖求解 · 示例请求", Examples: examples}
	writeJSON(filepath.Join(*out, "examples.json"), ef)
	fmt.Printf("[genrepo] examples.json: %d 个示例\n", len(examples))
	for _, e := range examples {
		fmt.Printf("  - %s: %s\n", e.ID, e.Title)
	}
}

func writeJSON(path string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
