package main

// foxsync admin diagnostics: what computers reported, grouped, short (DESIGN section 101). Read only.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

var diagAdminCommands = []adminCommand{
	{name: "diagnostics", help: "what computers reported, grouped: errors and steps (foxsync admin diagnostics -h)", run: cmdAdminDiagnostics},
}

const adminDiagUsage = `usage: foxsync admin diagnostics [--computer name or id] [--account id] [--step s] [--level off|errors|detailed] [--since 1h] [--json]`

// diagLines is the most it prints.
const diagLines = 30

type diagRow struct {
	Computer string            `json:"computer"`
	Step     string            `json:"step"`
	Layer    string            `json:"layer,omitempty"`
	Result   string            `json:"result"`
	Code     string            `json:"code,omitempty"`
	Times    uint64            `json:"times"`
	Found    map[string]uint64 `json:"found,omitempty"`
	LeftOut  map[string]uint64 `json:"left_out,omitempty"`
	Why      map[string]uint64 `json:"why,omitempty"`
	Uploaded map[string]uint64 `json:"uploaded,omitempty"`
	Written  map[string]uint64 `json:"written,omitempty"`
	Avg      map[string]uint64 `json:"avg,omitempty"` // of the times, bytes, requests
	Last     int64             `json:"last"`
}

type diagReport struct {
	Computer string            `json:"computer"`
	At       int64             `json:"at"`
	Step     string            `json:"step"`
	Layer    string            `json:"layer"`
	Result   string            `json:"result"`
	Code     string            `json:"code"`
	Count    uint64            `json:"count"`
	Found    map[string]uint64 `json:"found"`
	LeftOut  map[string]uint64 `json:"left_out"`
	Why      map[string]uint64 `json:"why"`
	Uploaded map[string]uint64 `json:"uploaded"`
	Written  map[string]uint64 `json:"written"`
}

var diagAmounts = []string{"duration_ms", "bytes", "requests", "parallel", "read_ms", "encrypt_ms", "server_ms", "transfer_ms", "apply_ms"}

// diagGroup puts the errors and the steps together: one row per computer, step, layer, result and code. Counts are the
// largest seen (a sync repeats them), times and sizes the average.
func diagGroup(errs, steps []json.RawMessage) ([]diagRow, error) {
	rows := map[string]*diagRow{}
	sums := map[string]map[string]uint64{}
	add := func(raw json.RawMessage, detailed bool) error {
		var r diagReport
		var n map[string]any
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &n); err != nil {
			return err
		}
		if !detailed {
			r.Result = "error"
		}
		if r.Layer == "none" {
			r.Layer = ""
		}
		key := strings.Join([]string{r.Computer, r.Step, r.Layer, r.Result, r.Code}, "\x00")
		g := rows[key]
		if g == nil {
			g = &diagRow{Computer: r.Computer, Step: r.Step, Layer: r.Layer, Result: r.Result, Code: r.Code, Found: map[string]uint64{}, LeftOut: map[string]uint64{},
				Why: map[string]uint64{}, Uploaded: map[string]uint64{}, Written: map[string]uint64{}, Avg: map[string]uint64{}}
			rows[key], sums[key] = g, map[string]uint64{}
		}
		g.Times += max(r.Count, 1)
		g.Last = max(g.Last, r.At)
		for _, p := range []struct{ into, from map[string]uint64 }{{g.Found, r.Found}, {g.LeftOut, r.LeftOut}, {g.Why, r.Why}, {g.Uploaded, r.Uploaded}, {g.Written, r.Written}} {
			for k, v := range p.from {
				p.into[k] = max(p.into[k], v)
			}
		}
		for _, k := range diagAmounts {
			if v, ok := n[k].(float64); ok && v > 0 {
				sums[key][k] += uint64(v)
			}
		}
		return nil
	}
	for _, e := range errs {
		if err := add(e, false); err != nil {
			return nil, err
		}
	}
	for _, s := range steps {
		if err := add(s, true); err != nil {
			return nil, err
		}
	}
	out := make([]diagRow, 0, len(rows))
	for key, g := range rows {
		for k, v := range sums[key] {
			g.Avg[k] = v / g.Times
		}
		out = append(out, *g)
	}
	// errors and failures first, then the newest
	bad := func(r diagRow) int {
		if r.Result == "error" || r.Result == "failed" {
			return 0
		}
		return 1
	}
	slices.SortFunc(out, func(a, b diagRow) int {
		return cmp.Or(cmp.Compare(bad(a), bad(b)), cmp.Compare(b.Last, a.Last), cmp.Compare(a.Computer+a.Step+a.Layer, b.Computer+b.Step+b.Layer))
	})
	return out, nil
}

func (r diagRow) line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", r.Computer, r.Step)
	if r.Layer != "" {
		b.WriteString("/" + r.Layer)
	}
	b.WriteString(" " + r.Result)
	if r.Code != "" {
		b.WriteString(":" + r.Code)
	}
	fmt.Fprintf(&b, " x%d %s", r.Times, time.UnixMilli(r.Last).Format("2 Jan 15:04"))
	part := func(name string, m map[string]uint64) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString(" " + name)
		for _, k := range keys {
			b.WriteString(" " + k + "=" + strconv.FormatUint(m[k], 10))
		}
	}
	part("found", r.Found)
	part("left", r.LeftOut)
	part("why", r.Why)
	if r.Step == "upload" && r.Result != "error" && len(r.Uploaded) == 0 {
		b.WriteString(" up nothing")
	}
	part("up", r.Uploaded)
	part("wrote", r.Written)
	part("avg", r.Avg)
	return b.String()
}

func cmdAdminDiagnostics(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin diagnostics", flag.ContinueOnError)
	computer := fs.String("computer", "", "a computer's name or id")
	account := fs.String("account", "", "an account's id")
	step := fs.String("step", "", "one step, e.g. scan, upload, push, update_place")
	level := fs.String("level", "", "off, errors or detailed")
	since := fs.Duration("since", 0, "only the last e.g. 1h or 30m")
	asJSON := fs.Bool("json", false, "print JSON")
	words, err := parse(fs, args)
	if err != nil {
		var ee *exitError
		if errors.As(err, &ee) && ee.code == 0 {
			return &exitError{0, adminDiagUsage}
		}
		return err
	}
	if len(words) != 0 {
		return usageErr("%s", adminDiagUsage)
	}
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	if api.ValidULID(*computer) {
		set("computer", *computer)
	} else {
		set("q", *computer)
	}
	set("account", *account)
	set("step", *step)
	set("level", *level)
	if *since > 0 {
		set("since", strconv.Itoa(max(int(since.Minutes()), 1)))
	}
	raw, err := e.API.AdminList(ctx, "diag", q)
	if err != nil {
		return explainAdminErr(err)
	}
	var view struct {
		ServerOn bool              `json:"server_on"`
		Events   []json.RawMessage `json:"events"`
		Steps    []json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return err
	}
	rows, err := diagGroup(view.Events, view.Steps)
	if err != nil {
		return err
	}
	more := 0
	if len(rows) > diagLines-1 {
		more, rows = len(rows)-(diagLines-1), rows[:diagLines-1]
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(map[string]any{"server_on": view.ServerOn, "rows": rows, "more": more})
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "Nothing was reported that matches.")
		return nil
	}
	for _, r := range rows {
		fmt.Fprintln(out, r.line())
	}
	if more > 0 {
		fmt.Fprintf(out, "%d more; narrow with --computer, --step or --since\n", more)
	}
	return nil
}
