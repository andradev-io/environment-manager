"""Steps B and D: derive an install id per manager from Repology with no human,
score it against the hand-curated truth, and try the homepage heuristic.

Inputs: packages.json, project_judgement.json, $PKGMAP_CACHE/repology.json and
the manager indexes. Outputs: results.csv (one row per judged pair) and
summary.json, both next to this script, and a printed summary.
"""
import collections
import csv
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402
import lookup  # noqa: E402

REPO = {"debian": "debian_13", "ubuntu": "ubuntu_26_04", "arch": "arch", "aur": "aur", "fedora": "fedora_45",
        "nix": "nix_unstable", "brew": "homebrew", "cask": "homebrew_casks", "choco": "chocolatey",
        "scoop": "scoop", "winget": None, "flatpak": None}
AUX = re.compile(r"(-dev|-devel|-doc|-docs|-data|-common|-debuginfo|-debugsource|-dbgsym|-static|-tests?|"
                 r"-examples|-libs|-minimal|-venv|-full)$|^lib|^python3?-|^mingw|^perl-|^ruby-|^node-|^golang-.+-dev$")
STATUS = {"newest": 0, "unique": 0, "outdated": 1, "legacy": 2, "devel": 3, "rolling": 4, "noscheme": 5}
BUCKET = {"main": 0, "extras": 1}


def candidate_ids(mgr, p):
    if mgr in ("debian", "ubuntu", "fedora"):
        ids = p.get("binnames") or [p.get("binname") or p.get("srcname")]
    elif mgr in ("arch", "aur", "choco"):
        ids = [p.get("binname") or p.get("srcname")]
    elif mgr == "scoop":
        ids = [f"{p.get('subrepo', 'main')}/{p.get('binname') or p.get('srcname')}"]
    else:  # nix attribute path, brew formula, cask token
        ids = [p.get("srcname") or p.get("binname")]
    return [i for i in ids if i]


def auto_pick(mgr, query, project, packages):
    """The no-human rule. Returns (id, number of distinct candidates)."""
    repo = REPO[mgr]
    if not repo:
        return None, 0
    cands = {}
    for p in packages:
        if p["repo"] != repo:
            continue
        for i in candidate_ids(mgr, p):
            if AUX.search(i.split("/")[-1]):
                continue
            rank = STATUS.get(p.get("status"), 6)
            cands[i] = min(cands.get(i, 9), rank)
    if not cands:
        return None, 0

    def key(i):
        base = i.split("/")[-1].lower()
        bucket = BUCKET.get(i.split("/")[0], 2) if mgr == "scoop" else 0
        return (base != query.lower(), base != (project or "").lower(), cands[i], bucket, len(i), i)
    return sorted(cands, key=key)[0], len(cands)


def main():
    data = common.load_packages()
    judged = common.read_json(os.path.join(common.HERE, "project_judgement.json"))
    rep = common.read_json(os.path.join(common.cache_dir(), "repology.json"))
    etypes = common.read_json(os.path.join(common.HERE, "error_types.json"))
    rows = []
    for pkg in data["packages"]:
        name = pkg["name"]
        r = rep[name]
        for mgr in data["managers"]:
            if mgr not in pkg["truth"]:
                continue  # aur only where official Arch lacks it; flatpak only for GUI apps
            truth = pkg["truth"][mgr]
            auto, ncand = auto_pick(mgr, name, r["project"], r["packages"])
            inf = lookup.info(mgr, auto) if auto else None
            hp = (inf or {}).get("homepage") or []
            hp_state = common.homepage_state(hp, pkg["canonical"]) if inf else ("absent" if auto else "")
            fold = str.lower if mgr in ("choco", "scoop", "winget") else str
            if truth:
                outcome = "miss" if not auto else ("correct" if fold(auto) in map(fold, truth) else "wrong")
            else:
                outcome = "correct_absent" if not auto else "false_positive"
            # Baseline N (no Repology): the plain name itself, if the manager's index has it;
            # for winget, the first row of `winget search <name>`.
            nid = None
            if mgr == "scoop":
                nid = next((f"{b}/{name}" for b in ("main", "extras") if lookup.info(mgr, f"{b}/{name}")), None)
            elif mgr == "winget":
                nid = lookup.winget_search_first(name)
            elif mgr != "flatpak" and lookup.info(mgr, name):
                nid = name
            ninf = lookup.info(mgr, nid) if nid else None
            if ninf and ninf.get("real_id"):
                nid = ninf["real_id"]  # brew/cask alias or rename, e.g. cask docker -> docker-desktop
            n_hp = common.homepage_state((ninf or {}).get("homepage") or [], pkg["canonical"]) if ninf else ""
            if truth:
                n_out = "miss" if not nid else ("correct" if fold(nid) in map(fold, truth) else "wrong")
            else:
                n_out = "correct_absent" if not nid else "false_positive"
            tstates, tmissing = [], []
            for t in truth:
                ti = lookup.info(mgr, t)
                if ti is None:
                    tmissing.append(t)
                else:
                    tstates.append(common.homepage_state(ti.get("homepage") or [], pkg["canonical"]))
            tstate = next((s for s in ("match", "unknown", "mismatch") if s in tstates), "")
            # D: keep a pick only when its homepage matches the canonical URLs.
            if auto is None:
                heur = ""
            elif outcome == "correct":
                heur = "kept_correct" if hp_state == "match" else "rejected_correct"
            else:
                heur = "kept_wrong" if hp_state == "match" else "caught"
            rows.append({"package": name, "manager": mgr, "truth": " ".join(truth) or "-",
                         "repology_project": r["project"] or "", "strategy": r["strategy"] or "",
                         "project_verdict": judged[name]["verdict"], "auto_id": auto or "",
                         "candidates": ncand, "auto_in_index": "" if not auto else ("yes" if inf else "no"),
                         "outcome": outcome,
                         "error_type": etypes.get(f"{name}/{mgr}", "UNCLASSIFIED")
                         if outcome in ("wrong", "false_positive") else "",
                         "auto_homepage": " ".join(u for u in hp if u)[:120],
                         "homepage_state": hp_state, "heuristic": heur,
                         "truth_not_in_index": " ".join(tmissing), "truth_homepage_state": tstate,
                         "name_only_id": nid or "", "name_only_outcome": n_out,
                         "name_only_homepage_state": n_hp})
    with open(os.path.join(common.HERE, "results.csv"), "w", encoding="utf-8", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0]), lineterminator="\n")
        w.writeheader()
        w.writerows(rows)

    summary = {"pairs": len(rows), "per_manager": {}, "overall": {}, "heuristic": {}, "projects": {}}
    for mgr in data["managers"]:
        rs = [x for x in rows if x["manager"] == mgr]
        c = collections.Counter(x["outcome"] for x in rs)
        avail = sum(1 for x in rs if x["truth"] != "-")
        picked = sum(1 for x in rs if x["auto_id"])
        summary["per_manager"][mgr] = {
            "pairs": len(rs), "truth_available": avail, "truth_absent": len(rs) - avail,
            "repology_has_entry": picked,
            "covered_of_available": sum(1 for x in rs if x["truth"] != "-" and x["auto_id"]),
            "correct": c["correct"], "wrong": c["wrong"], "miss": c["miss"],
            "correct_absent": c["correct_absent"], "false_positive": c["false_positive"],
            "precision": round(c["correct"] / picked, 3) if picked else None,
            "recall": round(c["correct"] / avail, 3) if avail else None}
    c = collections.Counter(x["outcome"] for x in rows)
    avail = sum(1 for x in rows if x["truth"] != "-")
    picked = sum(1 for x in rows if x["auto_id"])
    summary["overall"] = dict(c, truth_available=avail, picked=picked,
                              correct_share_of_available=round(c["correct"] / avail, 3),
                              precision_of_picked=round(c["correct"] / picked, 3),
                              right_with_no_human_all_pairs=round((c["correct"] + c["correct_absent"]) / len(rows), 3))
    h = collections.Counter(x["heuristic"] for x in rows if x["heuristic"])
    bad = h["caught"] + h["kept_wrong"]
    good = h["kept_correct"] + h["rejected_correct"]
    summary["heuristic"] = dict(h, wrong_picks=bad, correct_picks=good,
                                catch_rate=round(h["caught"] / bad, 3) if bad else None,
                                false_reject_rate=round(h["rejected_correct"] / good, 3) if good else None,
                                precision_after=round(h["kept_correct"] / (h["kept_correct"] + h["kept_wrong"]), 3))
    # D3: three-way. match -> accept, mismatch -> reject, unknown/absent -> person reviews.
    d3 = collections.Counter()
    for x in rows:
        if not x["auto_id"]:
            continue
        good_pick = x["outcome"] == "correct"
        st = x["homepage_state"]
        action = "accept" if st == "match" else ("reject" if st == "mismatch" else "review")
        d3[f"{action}_{'correct' if good_pick else 'wrong'}"] += 1
    summary["heuristic_3way"] = dict(d3)
    summary["errors_by_type"] = {t: dict(collections.Counter(x["heuristic"] for x in rows if x["error_type"] == t))
                                 for t in sorted({x["error_type"] for x in rows if x["error_type"]})}
    # Truth-side check: how often the correct id itself carries a matching homepage.
    ts = collections.Counter(x["truth_homepage_state"] for x in rows if x["truth"] != "-")
    summary["truth_homepage_state"] = dict(ts)
    # Pipeline view: a picked id + strict homepage check D, no human.
    # src: "repology", "name" (baseline N), or "combined" (Repology, else N).
    def pick(x, src):
        if src == "repology" or (src == "combined" and x["auto_id"]):
            return x["auto_id"], x["outcome"], x["homepage_state"]
        if src in ("name", "combined"):
            return x["name_only_id"], x["name_only_outcome"], x["name_only_homepage_state"]

    def pipeline(rs, src="repology"):
        c = collections.Counter()
        for x in rs:
            pid, out, hp = pick(x, src)
            if not pid:
                c["gap" if x["truth"] != "-" else "absent_ok"] += 1
            elif hp != "match":
                c["to_review"] += 1
            else:
                c["auto_correct" if out == "correct" else "auto_wrong"] += 1
        n = len(rs)
        return dict(c, pairs=n, right_with_no_human=round((c["auto_correct"] + c["absent_ok"]) / n, 3),
                    wrong_with_no_human=round(c["auto_wrong"] / n, 3))
    covered = [x for x in rows if REPO[x["manager"]]]
    per = lambda src: {m: pipeline([x for x in rows if x["manager"] == m], src) for m in data["managers"]}
    summary["pipeline"] = {"all_managers": pipeline(rows), "repology_managers_only": pipeline(covered),
                           "per_manager": per("repology")}
    # Baseline N without Repology, and Repology-then-N.
    summary["name_only_baseline"] = {
        "raw": dict(collections.Counter(x["name_only_outcome"] for x in rows), pairs=len(rows)),
        "per_manager_raw": {m: dict(collections.Counter(x["name_only_outcome"] for x in rows if x["manager"] == m))
                            for m in data["managers"]},
        "pipeline_all": pipeline(rows, "name"), "per_manager": per("name")}
    summary["combined"] = {"raw": dict(collections.Counter(pick(x, "combined")[1] for x in rows)),
                           "pipeline_all": pipeline(rows, "combined"), "per_manager": per("combined")}
    # AUR: entries Repology offers although official Arch has the program.
    summary["aur_entries_when_official_arch_has_it"] = sum(
        1 for p in data["packages"] if p["truth"].get("arch")
        and any(q["repo"] == "aur" for q in rep[p["name"]]["packages"]))
    pj = collections.Counter(judged[p["name"]]["verdict"] for p in data["packages"])
    st = collections.Counter((rep[p["name"]]["strategy"] or "none").split(":")[0] for p in data["packages"])
    summary["projects"] = {"packages": len(data["packages"]), "verdicts": dict(pj), "strategy": dict(st),
                           "outcomes_by_strategy": {s: dict(collections.Counter(
                               x["outcome"] for x in rows if x["strategy"].split(":")[0] == s)) for s in ("S1", "S2")}}
    common.write_json(os.path.join(common.HERE, "summary.json"), summary)
    print(json.dumps(summary, indent=1))


if __name__ == "__main__":
    main()
