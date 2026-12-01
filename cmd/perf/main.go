// Command perf 是临时性能诊断：在全量仓库上按顺序求解请求，打印每个请求耗时与搜索统计。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"depsolver/internal/repo"
	"depsolver/internal/solver"
)

type reqFile struct {
	Requests []struct {
		ID      string         `json:"id"`
		Tags    []string       `json:"tags"`
		Request solver.Request `json:"request"`
	} `json:"requests"`
}

func main() {
	repoPath, reqPath := os.Args[1], os.Args[2]
	from, to := 0, 80
	if len(os.Args) > 3 {
		fmt.Sscanf(os.Args[3], "%d", &from)
	}
	if len(os.Args) > 4 {
		fmt.Sscanf(os.Args[4], "%d", &to)
	}
	r, err := repo.Load(repoPath)
	if err != nil {
		panic(err)
	}
	data, _ := os.ReadFile(reqPath)
	var rf reqFile
	if err := json.Unmarshal(data, &rf); err != nil {
		panic(err)
	}
	fmt.Printf("repo %d pkg / %d ver; %d requests; range [%d,%d]\n", r.PackageCount(), r.VersionCount(), len(rf.Requests), from, to)
	var slow []string
	for i, cs := range rf.Requests {
		if i < from || i > to {
			continue
		}
		t := time.Now()
		res := solver.Solve(r, cs.Request)
		d := time.Since(t)
		flag := ""
		if d > 200*time.Millisecond || res.Stats.Attempts > 2000 {
			flag = " <<< SLOW"
			slow = append(slow, fmt.Sprintf("%d %s %s %s attempts=%d back=%d vars=%d", i, cs.ID, cs.Tags, d, res.Stats.Attempts, res.Stats.Backtracks, res.Stats.Variables))
		}
		st := "SAT"
		if !res.OK {
			st = "UNSAT"
		}
		fmt.Printf("[%d] %s %s %s %s dur=%s att=%d back=%d nodes=%d vars=%d%s\n",
			i, cs.ID, cs.Tags, st, func() string {
				if res.Conflict != nil {
					return res.Conflict.Kind
				}
				return ""
			}(), d.Round(time.Millisecond), res.Stats.Attempts, res.Stats.Backtracks, res.Stats.SearchNodes, res.Stats.Variables, flag)
		os.Stdout.Sync()
	}
	fmt.Println("=== slow ===")
	for _, s := range slow {
		fmt.Println(s)
	}
}
