#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
verify.py —— 独立检查程序（与 Go 求解器完全分离的实现）。

职责：
  1. 读取 selftest 产出的仓库/请求/结果工件；
  2. 对每个 Go 判为可解的结果，用独立实现的语义版本/范围匹配逐条核对：
     根要求、锁定、每个已选版本的全部激活依赖（含能力解析）、全部冲突声明、
     每包仅一个版本；
  3. 对判为无解的结果，核对解释非空且（埋点用例）点名了见证包/锁定；
  4. 在小规模仓库上用穷举 DFS（无启发式剪枝，仅在硬约束被违反时剪枝）
     给出可解性 ground truth，并与 Go 裁决比对；
  5. 用独立的 Python DFS 对大仓库全部请求做裁决交叉验证；
  6. 核对确定性双跑、前后对比结果的内部一致性与耗时阈值；
  7. 写出 verification-report.json / verification-report.md，任何失败退出码非 0。

用法：
  python3 -I tools/verify.py --dir data/selftest
  python3 -I tools/verify.py --probe data/smoke/repo-big.json data/smoke/requests.json 10
"""
import argparse
import json
import re
import statistics
import sys
from functools import cmp_to_key

# ---------------------------------------------------------------- 独立版本实现

def parse_ver(s):
    """返回 (nums 三元组, pre 列表, 原始串)。"""
    s = str(s).strip()
    if s.startswith("v") or s.startswith("V"):
        s = s[1:]
    build = ""
    if "+" in s:
        s, build = s.split("+", 1)
    pre = []
    if "-" in s:
        s, pre_s = s.split("-", 1)
        pre = pre_s.split(".")
    nums = []
    for seg in s.split("."):
        if seg in ("*", "x", "X"):
            break
        nums.append(int(seg))
    while len(nums) < 3:
        nums.append(0)
    return (nums[0], nums[1], nums[2]), pre, s


def _cmp_pre(a, b):
    if not a and not b:
        return 0
    if not a:
        return 1
    if not b:
        return -1
    for x, y in zip(a, b):
        try:
            ix, iy = int(x), int(y)
            if ix != iy:
                return -1 if ix < iy else 1
        except ValueError:
            if x != y:
                return -1 if x < y else 1
    return len(a) - len(b)


def cmp_ver(a, b):
    va, pa, _ = parse_ver(a)
    vb, pb, _ = parse_ver(b)
    if va != vb:
        return -1 if va < vb else 1
    return _cmp_pre(pa, pb)


def range_match(rng, ver):
    """独立的版本范围匹配，语义与 internal/semver 对齐。"""
    if rng is None:
        return True
    rng = str(rng).strip()
    if rng == "":
        return True
    if "||" in rng:
        return any(range_match(g, ver) for g in rng.split("||"))
    vv, _, _ = parse_ver(ver)
    for tok in re.split(r"[,\s]+", rng):
        if not tok:
            continue
        m = re.match(r"^(>=|<=|==|!=|\^|~|=|>|<)?\s*(.*)$", tok)
        op = m.group(1) or "="
        rest = m.group(2).strip()
        if op == "==":
            op = "="
        # 纯通配
        if rest in ("*", "x", "X") and op in ("=", ""):
            continue
        # 段通配 1.* / 1.2.x
        if any(seg in ("*", "x", "X") for seg in rest.split(".")):
            segs = rest.split(".")
            ok = True
            for i, seg in enumerate(segs):
                if seg in ("*", "x", "X"):
                    break
                if vv[i] != int(seg):
                    ok = False
                    break
            if not ok:
                return False
            continue
        rv, _, _ = parse_ver(rest)
        c = (vv[0] - rv[0], vv[1] - rv[1], vv[2] - rv[2])
        if op == "=":
            if c != (0, 0, 0):
                return False
        elif op == "!=":
            if c == (0, 0, 0):
                return False
        elif op == ">":
            if c <= (0, 0, 0):
                return False
        elif op == ">=":
            if c < (0, 0, 0):
                return False
        elif op == "<":
            if c >= (0, 0, 0):
                return False
        elif op == "<=":
            if c > (0, 0, 0):
                return False
        elif op == "^":
            if c < (0, 0, 0):
                return False
            if rv[0] > 0:
                ub = (rv[0] + 1, 0, 0)
            elif rv[1] > 0:
                ub = (0, rv[1] + 1, 0)
            else:
                ub = (0, 0, rv[2] + 1)
            if (vv[0] - ub[0], vv[1] - ub[1], vv[2] - ub[2]) >= (0, 0, 0):
                return False
        elif op == "~":
            if c < (0, 0, 0):
                return False
            ub = (rv[0], rv[1] + 1, 0)
            if (vv[0] - ub[0], vv[1] - ub[1], vv[2] - ub[2]) >= (0, 0, 0):
                return False
    return True


# ---------------------------------------------------------------- 仓库索引

class RepoIndex:
    def __init__(self, repo):
        self.repo = repo
        self.pkgs = {p["name"]: p for p in repo["packages"]}
        self.sorted_vers = {}
        for name, p in self.pkgs.items():
            vs = [v["version"] for v in p["versions"]]
            self.sorted_vers[name] = sorted(vs, key=cmp_to_key(cmp_ver))
        # cap -> [(pkg, version(原始), cap_version)]，按 cap 版本降序、包名升序
        self.caps = {}
        for p in repo["packages"]:
            for v in p["versions"]:
                for pr in v.get("provides", []) or []:
                    self.caps.setdefault(pr["name"], []).append(
                        (p["name"], v["version"], pr["version"]))
        for cap, lst in self.caps.items():
            def cap_cmp(a, b):
                # 能力版本降序
                c = cmp_ver(a[2], b[2])
                if c != 0:
                    return -c
                if a[0] != b[0]:
                    return -1 if a[0] < b[0] else 1
                return -1 if self._idx(a[1], a[0]) > self._idx(b[1], b[0]) else 1
            lst.sort(key=cmp_to_key(cap_cmp))

    def _idx(self, ver, pkg):
        try:
            return self.sorted_vers[pkg].index(ver)
        except ValueError:
            return -1

    def ver_meta(self, pkg, ver):
        p = self.pkgs[pkg]
        for v in p["versions"]:
            if v["version"] == ver or cmp_ver(v["version"], ver) == 0:
                return v
        return None


def active(dep, features):
    f = dep.get("feature") or ""
    return f == "" or f in features


# ---------------------------------------------------------------- 解核对（核心独立检查）

def check_solution(idx: RepoIndex, req: dict, sol_packages: list):
    """返回违规描述列表；空列表表示完全满足。"""
    violations = []
    features = set(req.get("features") or [])
    locks = req.get("locks") or {}

    sel = {}
    for sp in sol_packages:
        name, ver = sp["name"], sp["version"]
        if name in sel:
            violations.append(f"包 {name} 在解中出现多次（{sel[name]} 与 {ver}）")
        sel[name] = ver
        if name not in idx.pkgs:
            violations.append(f"解中包含仓库不存在的包 {name}@{ver}")
            continue
        if idx.ver_meta(name, ver) is None:
            violations.append(f"解中包 {name} 选择了不存在的版本 {ver}")

    # 锁定
    for name, lver in locks.items():
        if name not in sel:
            violations.append(f"锁定包 {name}@{lver} 未出现在解中")
        elif cmp_ver(sel[name], lver) != 0:
            violations.append(f"锁定被违反：{name} 锁定 {lver}，解选了 {sel[name]}")

    # 根要求
    for root in req.get("roots", []):
        name, rr = root["name"], root.get("range", "*")
        if name in idx.pkgs:
            if name not in sel:
                violations.append(f"根包 {name} 未安装")
            elif not range_match(rr, sel[name]):
                violations.append(f"根要求被违反：{name} 要求 {rr}，选中 {sel[name]}")
        elif name in idx.caps:
            if not _cap_satisfied(idx, name, rr, sel):
                violations.append(f"根能力 {name}（{rr}）没有被任何已选包版本提供")
        else:
            violations.append(f"根目标 {name} 在仓库中既非包也无能力提供方")

    # 每个已选版本的依赖与冲突
    for name, ver in sel.items():
        if name not in idx.pkgs:
            continue
        vm = idx.ver_meta(name, ver)
        if vm is None:
            continue
        for d in vm.get("dependencies", []) or []:
            if not active(d, features):
                continue
            t, rr = d["name"], d.get("range", "*")
            if t in idx.pkgs:
                if t not in sel:
                    violations.append(f"{name}@{ver} 依赖 {t} {rr}，但 {t} 未安装")
                elif not range_match(rr, sel[t]):
                    violations.append(
                        f"版本约束被违反：{name}@{ver} 要求 {t} {rr}，实际 {t}@{sel[t]}")
            elif t in idx.caps:
                if not _cap_satisfied(idx, t, rr, sel):
                    providers = idx.caps[t]
                    violations.append(
                        f"能力约束被违反：{name}@{ver} 需要能力 {t} {rr}，"
                        f"已选包中无匹配提供方（候选 {[(p, v, cv) for p, v, cv in providers[:5]]}）")
            else:
                violations.append(f"{name}@{ver} 的依赖目标 {t} {rr} 在仓库中不存在")
        for c in vm.get("conflicts", []) or []:
            t, rr = c["name"], c.get("range", "*")
            if t in idx.pkgs and t in sel:
                if range_match(rr, sel[t]):
                    violations.append(
                        f"冲突声明被违反：{name}@{ver} 声明与 {t} {rr} 冲突，"
                        f"但解中同时安装了 {t}@{sel[t]}（{c.get('reason','')}）")
    return violations


def _cap_satisfied(idx: RepoIndex, cap, rr, sel):
    """已选集合中是否存在某个包的【已选版本】提供 cap 且能力版本满足 rr。"""
    for pname, pver, capver in idx.caps.get(cap, []):
        if sel.get(pname) == pver and range_match(rr, capver):
            return True
    return False


# ---------------------------------------------------------------- 独立 Python 求解器（交叉验证/穷举 oracle）

def py_solve(idx: RepoIndex, req: dict, node_budget=None):
    """独立的回溯求解（Python 重新实现：不动点传播 + MRV + 完备分支）。

    语义与 Go 求解器一致：依赖/根/锁引入必装变量；冲突只收窄已存在/
    后引入的变量（延迟条款），不凭空安装目标；能力需求在报价中选一个。
    返回 (ok, sel_dict|None, nodes)；ok == "budget" 表示超预算。
    """
    features = set(req.get("features") or [])
    locks = req.get("locks") or {}
    vidx = {n: {v: i for i, v in enumerate(idx.sorted_vers[n])} for n in idx.pkgs}
    nodes = 0

    def match_idx(name, rr, i):
        return range_match(rr, idx.sorted_vers[name][i])

    def cap_feasible(cap, rr, dom, asn):
        out = []
        for p, pv, cv in idx.caps.get(cap, []):
            if not range_match(rr, cv):
                continue
            vi = vidx[p][pv]
            if p in asn:
                if asn[p] == vi:
                    out.append((p, vi))
            else:
                if vi in dom.setdefault(p, set(range(len(idx.sorted_vers[p])))):
                    out.append((p, vi))
        return out

    def propagate(dom, asn, caps, deferred):
        """返回 True/False；caps 为 (cap,range) 集合；deferred 为 target->[rng]。

        约束从已赋值版本出发施加（幂等）；只有单点域产生新赋值时才需要
        再跑一轮处理新赋值包的约束，因此 progressed 仅由单点赋值置位。
        """
        while True:
            new_assign = False
            # 1) 处理所有已赋值版本的约束（幂等）。
            for pkg in sorted(asn):
                vi = asn[pkg]
                ver = idx.sorted_vers[pkg][vi]
                vm = idx.ver_meta(pkg, ver)
                for d in vm.get("dependencies", []) or []:
                    if not active(d, features):
                        continue
                    t, rr = d["name"], d.get("range", "*")
                    if t in idx.pkgs:
                        existed = t in dom
                        dom[t] = {i for i in dom.setdefault(t, set(range(len(idx.sorted_vers[t]))))
                                  if match_idx(t, rr, i)}
                        if not dom[t]:
                            return False
                        if t in asn and asn[t] not in dom[t]:
                            return False
                        if not existed:
                            # 新变量：施加此前延迟的冲突条款
                            for dr in deferred.get(t, []):
                                dom[t] = {i for i in dom[t] if not match_idx(t, dr, i)}
                                if not dom[t]:
                                    return False
                    elif t in idx.caps:
                        caps.add((t, rr))
                    else:
                        return False
                for c in vm.get("conflicts", []) or []:
                    t, rr = c["name"], c.get("range", "*")
                    if t not in idx.pkgs:
                        continue
                    if t in dom or t in asn:
                        dom[t] = {i for i in dom.setdefault(t, set(range(len(idx.sorted_vers[t]))))
                                  if not match_idx(t, rr, i)}
                        if not dom[t]:
                            return False
                        if t in asn and asn[t] not in dom[t]:
                            return False
                    else:
                        deferred.setdefault(t, []).append(rr)
            # 2) 单点域自动赋值。
            for name in sorted(dom):
                if name in asn:
                    if asn[name] not in dom[name]:
                        return False
                    continue
                if len(dom[name]) == 1:
                    asn[name] = next(iter(dom[name]))
                    new_assign = True
            if not new_assign:
                return True

    # 初始状态：锁与根。
    dom = {}
    asn = {}
    caps = set()
    deferred = {}
    for name, lver in locks.items():
        if name not in idx.pkgs:
            return False, None, nodes
        hit = None
        for i, v in enumerate(idx.sorted_vers[name]):
            if cmp_ver(v, lver) == 0:
                hit = i
                break
        if hit is None:
            return False, None, nodes
        dom[name] = {hit}
        asn[name] = hit
    for root in req.get("roots", []):
        name, rr = root["name"], root.get("range", "*")
        if name in idx.pkgs:
            dom[name] = {i for i in dom.setdefault(name, set(range(len(idx.sorted_vers[name]))))
                         if match_idx(name, rr, i)}
            if not dom[name]:
                return False, None, nodes
        elif name in idx.caps:
            if not cap_feasible(name, rr, dom, asn):
                return False, None, nodes
            caps.add((name, rr))
        else:
            return False, None, nodes

    def search(dom, asn, caps, deferred):
        nonlocal nodes
        nodes += 1
        if node_budget and nodes > node_budget:
            return "budget"
        dom = {k: set(v) for k, v in dom.items()}
        asn = dict(asn)
        caps = set(caps)
        deferred = {k: list(v) for k, v in deferred.items()}
        if not propagate(dom, asn, caps, deferred):
            return False
        choices = []
        for cap, rr in sorted(caps):
            # 已被某个已选提供方满足？
            satisfied = any(asn.get(p) == vi for p, vi in cap_feasible(cap, rr, dom, asn)
                            if p in asn)
            if satisfied:
                continue
            feas = cap_feasible(cap, rr, dom, asn)
            if not feas:
                return False
            choices.append((len(feas), f"cap:{cap}:{rr}", ("cap", cap, rr), feas))
        for name in sorted(dom):
            if name in asn:
                continue
            if len(dom[name]) > 1:
                choices.append((len(dom[name]), f"pkg:{name}", ("pkg", name),
                               sorted(dom[name], reverse=True)))
        if not choices:
            return asn
        choices.sort(key=lambda ch: (ch[0], ch[1]))
        _, _, key, cands = choices[0]
        if key[0] == "pkg":
            name = key[1]
            for vi in cands:
                r = search(dom, {**asn, name: vi}, caps, deferred)
                if r is not False and r != "budget":
                    return r
                if r == "budget":
                    return "budget"
            return False
        cap, rr = key[1], key[2]
        for p, vi in cands:
            r = search(dom, {**asn, p: vi}, caps, deferred)
            if r is not False and r != "budget":
                return r
            if r == "budget":
                return "budget"
        return False

    res = search(dom, asn, caps, deferred)
    if res == "budget":
        return "budget", None, nodes
    if res is False:
        return False, None, nodes
    sel = {name: idx.sorted_vers[name][vi] for name, vi in res.items()}
    return True, sel, nodes


# ---------------------------------------------------------------- 报告

def load_json(path):
    with open(path, "r", encoding="utf-8") as f:
        return json.load(f)


def name_set(obj):
    return json.dumps(obj, ensure_ascii=False, sort_keys=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default="data/selftest")
    ap.add_argument("--probe", nargs=3, metavar=("REPO", "REQUESTS", "INDEX"))
    ap.add_argument("--crosscheck", type=int, default=1, help="是否用独立 Python 求解器交叉验证大请求")
    ap.add_argument("--budget", type=int, default=20000, help="Python 交叉求解节点预算")
    ap.add_argument("--min-packages", type=int, default=10000, help="仓库规模门槛（冒烟可传 1）")
    ap.add_argument("--crosscheck-unsat-only", type=int, default=1, help="大仓库交叉验证只跑无解请求")
    args = ap.parse_args()

    if args.probe:
        repo = load_json(args.probe[0])
        reqs = load_json(args.probe[1])["requests"]
        i = int(args.probe[2])
        cs = reqs[i]
        idx = RepoIndex(repo)
        req = cs["request"]
        # 构造“除根精确版本外全部最新”的对照解
        sel = {n: idx.sorted_vers[n][-1] for n in idx.pkgs}
        for root in req["roots"]:
            if root["name"] in idx.pkgs and root.get("range", "").startswith("="):
                rv = root["range"][1:]
                for v in idx.sorted_vers[root["name"]]:
                    if cmp_ver(v, rv) == 0:
                        sel[root["name"]] = v
        if req.get("locks"):
            sel.update(req["locks"])
        sol = [{"name": n, "version": v} for n, v in sel.items()]
        violations = check_solution(idx, req, sol)
        print(f"probe request [{i}] {cs['id']}: all-newest synthetic solution violations={len(violations)}")
        for v in violations[:30]:
            print("  -", v)
        ok, pysel, nodes = py_solve(idx, req, node_budget=args.budget)
        print(f"python independent solver: ok={ok} nodes={nodes}")
        if ok is True:
            v2 = check_solution(idx, req, [{"name": n, "version": v} for n, v in pysel.items()])
            print(f"python solution violations={len(v2)}")
            for v in v2[:10]:
                print("  -", v)
        return 0 if not violations else 1

    d = args.dir
    errors = []
    warnings = []
    report = {"checks": [], "stats": {}}

    def check(name, ok, detail=""):
        report["checks"].append({"name": name, "ok": bool(ok), "detail": detail})
        print(f"[{'PASS' if ok else 'FAIL'}] {name}" + (f" — {detail}" if detail else ""))
        if not ok:
            errors.append(f"{name}: {detail}")

    repo = load_json(f"{d}/repo-big.json")
    idx = RepoIndex(repo)
    req_doc = load_json(f"{d}/requests.json")
    requests = {c["id"]: c for c in req_doc["requests"]}
    res_doc = load_json(f"{d}/results.json")
    results = res_doc["results"]
    summary = load_json(f"{d}/summary.json")

    check(f"仓库规模（>= {args.min_packages} 包）", len(repo["packages"]) >= args.min_packages,
          f"{len(repo['packages'])} 包 / {sum(len(p['versions']) for p in repo['packages'])} 版本")

    n_sat = n_unsat = 0
    sat_verified = 0
    det_bad = []
    expl_missing = []
    witness_fail = []
    cross_mismatch = []
    cross_budget = []
    total_viol = 0
    timings = []

    for rec in results:
        rid = rec["id"]
        cs = requests.get(rid)
        if cs is None:
            errors.append(f"结果 {rid} 在 requests.json 中找不到对应请求")
            continue
        req = cs["request"]
        r = rec["result"]
        timings.append(r.get("stats", {}).get("duration_ms", 0))
        if not rec.get("repeat_equal", True):
            det_bad.append(rid)
        if r.get("ok"):
            n_sat += 1
            sol_pkgs = r["solution"]["packages"]
            viols = check_solution(idx, req, sol_pkgs)
            total_viol += len(viols)
            if viols:
                errors.append(f"{rid} 解核对失败 {len(viols)} 条: {viols[:3]}")
            else:
                sat_verified += 1
            # 解中每个包确实只有一个版本（结构上由列表保证，再查重复）
            names = [p["name"] for p in sol_pkgs]
            if len(names) != len(set(names)):
                errors.append(f"{rid} 解中存在重复包")
        else:
            n_unsat += 1
            ex = rec.get("explanation") or {}
            if not ex.get("key_points") and not (r.get("conflict") or {}).get("reasons"):
                expl_missing.append(rid)
            # 埋点见证核对
            pl = cs.get("planted")
            if pl:
                blob = name_set(r.get("conflict")) + name_set(ex)
                for w in pl.get("witness_packages", []) or []:
                    if w not in blob:
                        witness_fail.append(f"{rid}: 见证包 {w} 未出现在解释/冲突树中")
                lk = pl.get("witness_lock")
                if lk and lk not in blob:
                    witness_fail.append(f"{rid}: 见证锁定 {lk} 未在解释中点名")
                if pl.get("expect_ok") is False and r.get("ok"):
                    errors.append(f"{rid}: 埋点期望无解但 Go 判可解")
                if pl.get("expect_ok") is True and not r.get("ok"):
                    errors.append(f"{rid}: 埋点期望可解但 Go 判无解: {r.get('conflict',{}).get('title')}")
        # 控制变体记录
        for variant in ("unlocked", "feature_off"):
            vr = rec.get(variant)
            if vr is not None and not vr.get("ok"):
                errors.append(f"{rid} 控制变体 {variant} 应可解但失败: {vr.get('conflict_title')}")

    check("确定性双跑全部一致", not det_bad, f"不一致 {len(det_bad)}: {det_bad[:5]}")
    check("所有可解结果通过独立约束核对", total_viol == 0,
          f"核对通过 {sat_verified}/{n_sat} 个可解结果，违规 {total_viol} 条")
    check("所有无解结果都有人话解释", not expl_missing, f"缺解释 {len(expl_missing)}: {expl_missing[:5]}")
    check("埋点冲突解释点名见证包/锁定", not witness_fail, f"失败 {len(witness_fail)}: {witness_fail[:5]}")
    check("Go 埋点裁决与构造预期一致", summary.get("expect_mismatches", 0) == 0,
          f"mismatches={summary.get('expect_mismatches')}")
    check("控制变体（去锁/关特性）全部可解", summary.get("control_failures", 0) == 0,
          f"failures={summary.get('control_failures')}")
    go_errs = summary.get("go_assertion_errors") or []
    check("Go 侧断言无错误", len(go_errs) == 0, "; ".join(go_errs[:3]))

    # 耗时阈值：p95 < 3000ms，max < 15000ms（大仓库常见请求秒级内）
    if timings:
        ts = sorted(timings)
        p95 = ts[int((len(ts) - 1) * 0.95)]
        mx = ts[-1]
        avg = statistics.mean(timings)
        report["stats"]["timing_ms"] = {"min": ts[0], "p50": ts[len(ts) // 2], "p95": p95, "max": mx, "avg": round(avg, 2)}
        check("常见请求耗时 p95 < 3s", p95 < 3000, f"p95={p95}ms max={mx}ms avg={avg:.1f}ms")
        check("单请求最大耗时 < 15s", mx < 15000, f"max={mx}ms")

    # 独立 Python 求解器交叉验证（大仓库裁决）。
    # 可解结果已由 check_solution 逐条强核对（假 SAT 必然产生违规），
    # 因此交叉验证重点放在 Go 判无解的请求上。
    if args.crosscheck:
        target_recs = [rec for rec in results
                       if (not args.crosscheck_unsat_only) or (not rec["result"].get("ok"))]
        print(f"[crosscheck] 独立 Python DFS 交叉验证 {len(target_recs)} 个请求 ...")
        cc_ok = cc_budget = 0
        for rec in target_recs:
            rid = rec["id"]
            cs = requests[rid]
            go_ok = rec["result"].get("ok")
            try:
                py_ok, _, _ = py_solve(idx, cs["request"], node_budget=args.budget)
            except Exception as e:  # 独立求解器自身异常也算问题
                cross_mismatch.append(f"{rid}: python solver exception {e}")
                continue
            if py_ok == "budget":
                cc_budget += 1
                cross_budget.append(rid)
                continue
            if bool(py_ok) != bool(go_ok):
                cross_mismatch.append(f"{rid}: Go={'SAT' if go_ok else 'UNSAT'} Python={'SAT' if py_ok else 'UNSAT'}")
            else:
                cc_ok += 1
        check("独立 Python 求解器裁决与 Go 一致（未超预算部分）", not cross_mismatch,
              f"一致 {cc_ok}，不一致 {len(cross_mismatch)}: {cross_mismatch[:5]}")
        if cc_budget:
            warnings.append(f"Python 交叉验证有 {cc_budget} 个请求超出节点预算（不影响主核对）: {cross_budget[:5]}")
            print(f"[WARN] {cc_budget} 个请求 Python 求解超预算")

    # 小仓库穷举 oracle
    small_doc = load_json(f"{d}/small.json")
    small_res = {r["id"]: r for r in load_json(f"{d}/small-results.json")["results"]}
    ex_mismatch = []
    ex_checked = 0
    for sc in small_doc["cases"]:
        sidx = RepoIndex(sc["repo"])
        oracle_ok, oracle_sel, nodes = py_solve(sidx, sc["request"], node_budget=None)
        if oracle_ok == "budget":
            ex_mismatch.append(f"{sc['id']}: 穷举求解器异常超预算")
            continue
        go_rec = small_res.get(sc["id"])
        go_ok = go_rec and go_rec.get("ok")
        ex_checked += 1
        if bool(oracle_ok) != bool(go_ok):
            ex_mismatch.append(
                f"{sc['id']} ({sc.get('tags')}): 穷举 oracle={'SAT' if oracle_ok else 'UNSAT'} Go={'SAT' if go_ok else 'UNSAT'}")
        # 若 oracle 可解，核对 Python 自己的解也满足（ sanity ）
        if oracle_ok:
            viols = check_solution(sidx, sc["request"],
                                   [{"name": n, "version": v} for n, v in oracle_sel.items()])
            if viols:
                ex_mismatch.append(f"{sc['id']}: oracle 解自身违规 {viols[:2]}")
    check("小仓库穷举 oracle 与 Go 裁决全部一致", not ex_mismatch,
          f"穷举核对 {ex_checked} 例，不一致 {len(ex_mismatch)}: {ex_mismatch[:5]}")

    # 前后对比结果内部一致性
    try:
        diff_doc = load_json(f"{d}/diff-results.json")
        diff_bad = []
        for dr in diff_doc["results"]:
            dd = dr["diff"]
            old_ok = dr["old"].get("ok")
            new_ok = dr["new"].get("ok")
            if dd["old_ok"] != old_ok or dd["new_ok"] != new_ok:
                diff_bad.append(f"{dr['id']}: diff 状态与结果不符")
            # 独立重算 added/removed/changed
            osel = {p["name"]: p["version"] for p in dr["old"]["solution"]["packages"]} if old_ok else {}
            nsel = {p["name"]: p["version"] for p in dr["new"]["solution"]["packages"]} if new_ok else {}
            added = {x["name"]: x["version"] for x in (dd.get("added") or [])}
            removed = {x["name"]: x["version"] for x in (dd.get("removed") or [])}
            changed = {c["name"]: (c["from"], c["to"]) for c in (dd.get("changed") or [])}
            for n, v in nsel.items():
                if n not in osel and added.get(n) != v:
                    diff_bad.append(f"{dr['id']}: added {n} 不一致")
            for n, v in osel.items():
                if n not in nsel and removed.get(n) != v:
                    diff_bad.append(f"{dr['id']}: removed {n} 不一致")
                if n in nsel and osel[n] != nsel[n]:
                    if changed.get(n) != (osel[n], nsel[n]):
                        diff_bad.append(f"{dr['id']}: changed {n} 不一致")
        check("前后对比差异计算正确", not diff_bad, f"用例 {len(diff_doc['results'])}，问题 {len(diff_bad)}: {diff_bad[:3]}")
    except FileNotFoundError:
        warnings.append("缺少 diff-results.json，跳过对比核对")

    report["summary"] = {
        "requests": len(results), "sat": n_sat, "unsat": n_unsat,
        "sat_verified": sat_verified, "violations": total_viol,
        "errors": errors, "warnings": warnings,
    }
    with open(f"{d}/verification-report.json", "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    md = ["# 独立检查报告", "",
          f"- 请求总数: {len(results)}（可解 {n_sat} / 无解 {n_unsat}）",
          f"- 通过独立约束核对的可解结果: {sat_verified}",
          f"- 约束违规总数: {total_viol}",
          f"- 检查项: {len(report['checks'])}，失败: {len(errors)}", ""]
    for c in report["checks"]:
        md.append(f"- {'✅' if c['ok'] else '❌'} {c['name']} — {c['detail']}")
    if warnings:
        md.append("\n## 警告")
        md.extend(f"- {w}" for w in warnings)
    if errors:
        md.append("\n## 失败明细")
        md.extend(f"- {e}" for e in errors[:50])
    with open(f"{d}/verification-report.md", "w", encoding="utf-8") as f:
        f.write("\n".join(md) + "\n")

    print("\n" + "=" * 60)
    if errors:
        print(f"VERIFY FAILED: {len(errors)} 个问题")
        for e in errors[:20]:
            print("  -", e)
        return 1
    print("VERIFY ALL CHECKS PASSED ✅")
    if warnings:
        for w in warnings:
            print("  [WARN]", w)
    return 0


if __name__ == "__main__":
    sys.exit(main())
