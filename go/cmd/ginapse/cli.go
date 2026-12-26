// cli.go — Fase 5 subcommands: search / stats / decay / doctor / compact /
// sync. These live over the same core as mcp/serve (buildProdCore) and are
// Go extensions (TS has no local CLI beyond the sync client in
// src/sync/cli.ts, which the sync subcommand ports). Output is JS-shaped
// JSON on stdout (the same writer the MCP surface uses), so scripts can
// pipe it.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/decision"
	"ginapse-go/internal/eval"
	mcpserver "ginapse-go/internal/mcp"
	storepkg "ginapse-go/internal/store"
	syncpkg "ginapse-go/internal/syncpkg"
)

// jsOut — JSJSON writer + stderr hint on error.
func jsOut(v any) {
	s, err := mcpserver.JSJSON(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[ginapse] serialize:", err)
		os.Exit(1)
	}
	fmt.Println(s)
}

// runSearch — ginapse search "query" [--project p] [--limit n]
// [--detail L1|L2|L3|full] [--flat]
func runSearch(args []string, c *core.GinapseCore) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	project := fs.String("project", "", "filter by project")
	limit := fs.Int64("limit", 10, "max results")
	detail := fs.String("detail", "L1", "detail level: L1|L2|L3|full")
	flat := fs.Bool("flat", false, "skip episode expansion (flat results)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: ginapse search \"query\" [--project p] [--limit n] [--detail L1] [--flat]")
	}
	input := core.MemSearchInput{
		Query:         strings.Join(rest, " "),
		Project:       projectOrDetect(*project),
		Limit:         *limit,
		Detail:        *detail,
		ExpandEpisode: !*flat,
	}
	res, err := c.MemSearch(input)
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runStats — ginapse stats [--project p]
func runStats(args []string, c *core.GinapseCore) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	project := fs.String("project", "", "filter by project")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res, err := c.MemStats(projectOrDetect(*project))
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runDecay — ginapse decay (RunDecayJob now; serve has the ticker).
func runDecay(args []string, c *core.GinapseCore) error {
	res, err := c.RunDecayJob()
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runDoctor — ginapse doctor <project> [--fix]
func runDoctor(args []string, c *core.GinapseCore) error {
	// flag.Parse stops at the first positional, so pull --fix out manually
	// to accept both `doctor --fix p` and `doctor p --fix`.
	var rest []string
	fix := false
	for _, a := range args {
		if a == "--fix" || a == "-fix" {
			fix = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) == 0 {
		return fmt.Errorf("usage: ginapse doctor <project> [--fix]")
	}
	if fix {
		res, err := c.MemDoctorFix(rest[0])
		if err != nil {
			return err
		}
		jsOut(res)
		return nil
	}
	res, err := c.MemDoctor(rest[0])
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runCompact — ginapse compact <project> [--threshold n] (Go extension:
// gives the core's ProjectCompaction a caller — TS never exposes it).
func runCompact(args []string, c *core.GinapseCore) error {
	fs := flag.NewFlagSet("compact", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	threshold := fs.Int64("threshold", 1000, "min observations before compacting (0 = force)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: ginapse compact <project> [--threshold n]")
	}
	res, err := c.MaybeCompactProject(rest[0], core.CompactionOptions{Threshold: intPtr(*threshold)})
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runNavigate — ginapse navigate <project> "question" [--target id] [--refresh]
// (Go extension: TS exposes mem_navigate only as a core method).
func runNavigate(args []string, c *core.GinapseCore) error {
	// Manual flag scan: flag.Parse stops at the first positional, and both
	// `navigate p q --target id` and `navigate --target id p q` must work.
	var rest []string
	target := ""
	refresh := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--target", "-target":
			if i+1 >= len(args) {
				return fmt.Errorf("--target needs a value")
			}
			i++
			target = args[i]
		case "--refresh", "-refresh":
			refresh = true
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) < 2 {
		return fmt.Errorf("usage: ginapse navigate <project> \"question\" [--target id] [--refresh]")
	}
	res, err := c.MemNavigate(rest[0], strings.Join(rest[1:], " "), core.NavigateOpts{
		Target:  target,
		Refresh: refresh,
	})
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runEnrich — ginapse enrich <project> <type> [--rate n] (Go extension:
// TS exposes mem_enrich only as a core method).
func runEnrich(args []string, c *core.GinapseCore) error {
	var rest []string
	rate := 5.0
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--rate", "-rate":
			if i+1 >= len(args) {
				return fmt.Errorf("--rate needs a value")
			}
			i++
			v, err := strconv.ParseFloat(args[i], 64)
			if err != nil {
				return fmt.Errorf("--rate: %w", err)
			}
			rate = v
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) < 2 {
		return fmt.Errorf("usage: ginapse enrich <project> <rescore_relations|extract_rationale|refresh_topology|re_embed> [--rate n]")
	}
	res, err := c.MemEnrich(rest[0], rest[1], rate)
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runEval — ginapse eval [project]: port of src/eval/index.ts runEvalCLI —
// R@5/R@10 for fts5_only, semantic, hybrid_v4 over a dataset generated from
// the store's own observations.
// runEvalLoCoMo — benchmark LoCoMo público: ginapse eval-locomo --data locomo10.json
func runEvalLoCoMo(args []string, c *core.GinapseCore) error {
	data := ""
	maxSamples := 0
	skip := 0
	k := 200
	skipIngest := false
	excludeAdversarial := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--data" && i+1 < len(args) {
			data = args[i+1]
			i++
		}
		if args[i] == "--samples" && i+1 < len(args) {
			fmt.Sscanf(args[i+1], "%d", &maxSamples)
			i++
		}
		if args[i] == "--skip" && i+1 < len(args) {
			fmt.Sscanf(args[i+1], "%d", &skip)
			i++
		}
		if args[i] == "--k" && i+1 < len(args) {
			fmt.Sscanf(args[i+1], "%d", &k)
			i++
		}
		if args[i] == "--skip-ingest" {
			skipIngest = true
		}
		if args[i] == "--exclude-adversarial" {
			excludeAdversarial = true
		}
	}
	if data == "" {
		return fmt.Errorf("uso: ginapse eval-locomo --data <locomo10.json> [--samples N] [--skip N] [--k 200] [--skip-ingest] [--exclude-adversarial]")
	}
	samples, err := eval.LoadLoCoMo(data)
	if err != nil {
		return err
	}
	if skip > 0 && skip < len(samples) {
		samples = samples[skip:]
	}
	if maxSamples > 0 && maxSamples < len(samples) {
		samples = samples[:maxSamples]
	}
	rep, err := eval.RunLoCoMo(c, samples, k, skipIngest, excludeAdversarial)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(b))
	return nil
}

func runEval(args []string, c *core.GinapseCore) error {
	project := ""
	if len(args) > 0 {
		project = args[0]
	}
	st := c.Store()
	vecs := c.Vectors()
	emb := c.Embedder()

	strategies := map[string]eval.SearchStrategy{
		"fts5_only": func(query, proj string) ([]core.SearchResult, error) {
			p := proj
			return st.Search(query, core.SearchOpts{Project: &p, Limit: 10})
		},
		"semantic": func(query, _ string) ([]core.SearchResult, error) {
			e, err := emb.EmbedQuery(query, nil)
			if err != nil {
				return nil, err
			}
			matches, err := vecs.Query(e, "drawer", 10, 0, false)
			if err != nil {
				return nil, err
			}
			out := make([]core.SearchResult, 0, len(matches))
			for _, m := range matches {
				out = append(out, core.SearchResult{
					Obs:     core.Observation{ID: m.ID},
					Score:   m.Score,
					Sources: []string{"semantic"},
				})
			}
			return out, nil
		},
		"hybrid_v4": func(query, proj string) ([]core.SearchResult, error) {
			e, err := emb.EmbedQuery(query, nil)
			if err != nil {
				return nil, err
			}
			var p *string
			if proj != "" {
				p = &proj
			}
			res, err := core.HybridV4(core.HybridV4Input{
				Query: query, QueryEmbedding: e, Project: p,
				Store: st, Vectors: vecs, Limit: 10,
				Now: func() int64 { return time.Now().UnixMilli() },
			})
			if err != nil {
				return nil, err
			}
			out := make([]core.SearchResult, 0, len(res))
			for _, r := range res {
				out = append(out, core.SearchResult{
					Obs:     r.Obs,
					Score:   r.Score,
					Excerpt: core.BuildExcerpt(r.Obs.Content, 150),
					Sources: r.Sources,
				})
			}
			return out, nil
		},
	}

	ev := &eval.Evaluator{}
	fmt.Fprintln(os.Stderr, "[eval] Generating dataset...")
	dataset, err := ev.GenerateDataset(st, eval.EvalDatasetOpts{Embedder: emb.ModelID()})
	if err != nil {
		return err
	}
	if project != "" {
		filtered := dataset.Questions[:0]
		for _, q := range dataset.Questions {
			if q.Project == project {
				filtered = append(filtered, q)
			}
		}
		dataset.Questions = filtered
	}
	fmt.Fprintf(os.Stderr, "[eval] Running %d strategies on %d questions...\n\n", len(strategies), len(dataset.Questions))

	results := ev.Run(dataset, strategies)
	comparison := ev.Compare(results)
	fmt.Println(comparison.Summary)
	fmt.Println("\nBy type (R@5):")
	types := map[string]bool{}
	for _, r := range results {
		for t := range r.ByType {
			types[t] = true
		}
	}
	sortedTypes := make([]string, 0, len(types))
	for t := range types {
		sortedTypes = append(sortedTypes, t)
	}
	sort.Strings(sortedTypes)
	for _, t := range sortedTypes {
		row := ""
		for _, r := range results {
			name := r.Strategy
			if len(name) > 12 {
				name = name[:12]
			}
			row += fmt.Sprintf("  %s:%s", padEnd(name, 12), pctStr(r.ByType[t]))
		}
		fmt.Printf("  %s %s\n", padEnd(t, 14), row)
	}
	return nil
}

func padEnd(s string, n int) string {
	for len(s) < n {
		s += " "
	}
	return s
}

func pctStr(n float64) string { return fmt.Sprintf("%.1f%%", n*100) }

// runDecide — ginapse decide <project> <task> "query" [--candidate id]...
// Fase 7 (Go-only): typed decision via the active engine (heuristic default,
// jev only with GINAPSE_DECISIONS=jev).
func runDecide(args []string, c *core.GinapseCore) error {
	var rest []string
	var candidates []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--candidate", "-candidate":
			if i+1 >= len(args) {
				return fmt.Errorf("--candidate needs a value")
			}
			i++
			candidates = append(candidates, args[i])
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) < 3 {
		return fmt.Errorf("usage: ginapse decide <project> <classify_intent|rank_candidates|detect_relation|dedup|classify_ingest> \"query\" [--candidate id]...")
	}
	res, err := c.MemDecide(rest[0], decision.Task(rest[1]), strings.Join(rest[2:], " "), candidates)
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runSync — port of src/sync/cli.ts: sync|push|pull|status against a cloud
// peer. ENGRAM_CLOUD_URL + GINAPSE_TOKEN; JSONVEC_URL selects the vector
// strategy exactly like TS (shared-model when set, re-embed otherwise).
func runSync(args []string, st *storepkg.Store, c *core.GinapseCore) error {
	cmd := "sync"
	if len(args) > 0 {
		cmd = args[0]
	}
	cloudURL := os.Getenv("ENGRAM_CLOUD_URL")
	token := os.Getenv("GINAPSE_TOKEN")

	if cloudURL == "" && cmd != "status" {
		return fmt.Errorf("[sync] ENGRAM_CLOUD_URL is required")
	}

	// TS: JSONVEC_URL → shared-model, else re-embed.
	strategy := core.VectorSyncReEmbed
	if os.Getenv("JSONVEC_URL") != "" {
		strategy = core.VectorSyncSharedModel
	}

	client, err := newSyncClient(cloudURL, token, st, c, strategy)
	if err != nil {
		return err
	}

	switch cmd {
	case "push":
		fmt.Fprintln(os.Stderr, "[sync] Pushing local → cloud...")
		res, err := client.Push()
		if err != nil {
			return err
		}
		printSyncResult("Pushed", &res)
	case "pull":
		fmt.Fprintln(os.Stderr, "[sync] Pulling cloud → local...")
		res, err := client.Pull()
		if err != nil {
			return err
		}
		printSyncResult("Pulled", &res)
	case "status":
		printSyncStatus(client, strategy)
	default: // "sync" — bidirectional
		fmt.Fprintf(os.Stderr, "[sync] Bidirectional sync (strategy: %s)...\n", strategy)
		pushed, pulled, err := client.Bidirectional()
		if err != nil {
			return err
		}
		printSyncResult("Push", &pushed)
		printSyncResult("Pull", &pulled)
		all := append(pushed.Conflicts, pulled.Conflicts...)
		if len(all) > 0 {
			fmt.Fprintf(os.Stderr, "\n%d conflict(s) need resolution — use mem_judge in your agent session.\n", len(all))
		} else {
			fmt.Fprintln(os.Stderr, "\n✓ Sync complete, no conflicts.")
		}
	}
	return nil
}

// newSyncClient — builds the Syncable + HTTP client over the prod wiring
// (concrete store: the sync engine needs the sync_manifest helpers).
func newSyncClient(cloudURL, token string, st *storepkg.Store, c *core.GinapseCore, strategy core.VectorSyncStrategy) (*syncpkg.Client, error) {
	sy, err := syncpkg.NewSyncable(st, c.Vectors(), c.Embedder())
	if err != nil {
		return nil, err
	}
	return syncpkg.NewClient(cloudURL, token, sy, strategy), nil
}

// printSyncResult — TS console.log line format.
func printSyncResult(verb string, res *core.SyncResult) {
	fmt.Fprintf(os.Stderr, "%s: imported=%d skipped=%d conflicts=%d\n",
		verb, res.Imported, res.Skipped, len(res.Conflicts))
	for _, cf := range res.Conflicts {
		fmt.Fprintf(os.Stderr, "  local:%s vs remote:%s — %s\n", cf.LocalID, cf.RemoteID, cf.Reason)
	}
}

// printSyncStatus — TS CLI status output (manifests + in/out of sync).
func printSyncStatus(client *syncpkg.Client, strategy core.VectorSyncStrategy) {
	local, err := client.Local.Manifest()
	if err != nil {
		fmt.Fprintln(os.Stderr, "[sync] local manifest:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "Local:")
	printManifest(&local)
	fmt.Fprintf(os.Stderr, "  strategy:     %s\n", strategy)
	if client.ServerURL == "" {
		return // TS: no cloudUrl → local manifest only
	}
	remote, err := client.Status()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Fprintln(os.Stderr, "\nCloud:")
	printManifest(&remote)
	if local.Checksum == remote.Checksum {
		fmt.Fprintln(os.Stderr, "\nStatus: ✓ in sync")
	} else {
		fmt.Fprintln(os.Stderr, "\nStatus: ⚠ out of sync")
	}
}

func printManifest(m *core.SyncManifest) {
	last := "never"
	if m.LastSyncAt != 0 {
		last = isoUTC(m.LastSyncAt)
	}
	fmt.Fprintf(os.Stderr, "  node_id:      %s\n", m.NodeID)
	fmt.Fprintf(os.Stderr, "  obs_count:    %d\n", m.ObsCount)
	fmt.Fprintf(os.Stderr, "  last_sync_at: %s\n", last)
	fmt.Fprintf(os.Stderr, "  checksum:     %s\n", m.Checksum)
}

// isoUTC — TS new Date(x).toISOString(): RFC3339 with milliseconds + Z.
func isoUTC(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// projectOrDetect — Fase 12/25: --project vacío → auto-detect (GINAPSE_PROJECT,
// git remote del repo que contiene el cwd, o basename del cwd).
func projectOrDetect(s string) *string {
	if s == "" {
		cwd, _ := os.Getwd()
		p := core.DetectProject(cwd)
		return &p
	}
	return &s
}

// runMergeProject — ginapse merge-project --from a --to b (Engram PR #1113).
func runMergeProject(args []string, c *core.GinapseCore) error {
	fs := flag.NewFlagSet("merge-project", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	from := fs.String("from", "", "proyecto origen")
	to := fs.String("to", "", "proyecto destino")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *from == "" || *to == "" {
		return fmt.Errorf("usage: ginapse merge-project --from a --to b")
	}
	res, err := c.MergeProject(*from, *to)
	if err != nil {
		return err
	}
	jsOut(res)
	return nil
}

// runGitSync — ginapse gitsync export|import [--project p] [--dir .]
// Export/import memoria de proyecto a <dir>/.ginapse/ (commiteable, estilo git).
func runGitSync(args []string, c *core.GinapseCore) error {
	fs := flag.NewFlagSet("gitsync", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	project := fs.String("project", "", "project (vacío → auto-detect)")
	dir := fs.String("dir", ".", "repo root donde crear .ginapse/")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: ginapse gitsync export|import [--project p] [--dir .]")
	}
	p := *projectOrDetect(*project)
	switch rest[0] {
	case "export":
		res, err := c.ExportProject(p, *dir)
		if err != nil {
			return err
		}
		jsOut(res)
	case "import":
		res, err := c.ImportProject(*dir, p)
		if err != nil {
			return err
		}
		jsOut(res)
	default:
		return fmt.Errorf("gitsync: comando desconocido %q (export|import)", rest[0])
	}
	return nil
}

func intPtr(n int64) *int64 { return &n }
