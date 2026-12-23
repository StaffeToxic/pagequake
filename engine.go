package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Op is a change applied to the collection between two page requests.
type Op string

const (
	opCreate     Op = "create"
	opDeleteHead Op = "delete-first-seen"
	opDeleteLast Op = "delete-last-seen"
	opDeleteNext Op = "delete-next-unseen"
	opUpdateHead Op = "update-first-seen"
	opUpdateNext Op = "update-next-unseen"
)

var writeOps = []Op{opCreate, opDeleteHead, opDeleteLast, opDeleteNext}

// Step applies Op after page After (1-based) is received.
type Step struct {
	After int `json:"after_page"`
	Op    Op  `json:"op"`
}

// Finding is one kind of violation with the shortest schedule that showed it.
type Finding struct {
	Kind     string   `json:"kind"`
	Schedule []Step   `json:"schedule"`
	IDs      []string `json:"ids,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Timeline []string `json:"timeline"`
}

// Report is the outcome of a run.
type Report struct {
	Trials   int       `json:"trials"`
	Skipped  int       `json:"skipped"`
	Findings []Finding `json:"findings"`
	Leaked   []string  `json:"leaked,omitempty"`
	// Truncated tells that a scan stopped at its page limit.
	Truncated bool `json:"truncated,omitempty"`
}

type runner struct {
	c      *Client
	report Report
}

type trial struct {
	findings    []Finding
	first, last int // pages of the undisturbed walk that hold the first and last seed
	applied     bool
}

// run tries schedules of length 0, 1, ... depth and keeps the first finding of each kind.
func run(ctx context.Context, c *Client, depth int) (Report, error) {
	r := &runner{c: c}
	base, err := r.trial(ctx, nil)
	if err != nil {
		return r.report, err
	}
	r.record(base.findings)
	if len(base.findings) > 0 {
		return r.report, nil // broken without any mutation: later results would only repeat it
	}
	if base.last <= base.first {
		return r.report, errors.New("all seeds fit in one page: raise seeds, or check that the API honours the page size")
	}
	ops := writeOps
	if c.cfg.Update.Path != "" {
		ops = append(slices.Clone(ops), opUpdateHead, opUpdateNext)
	}
	var steps []Step
	for p := base.first; p < base.last; p++ {
		for _, op := range ops {
			steps = append(steps, Step{p, op})
		}
	}
	level := [][]Step{nil}
	for range depth {
		var grown [][]Step
		for _, s := range level {
			for _, st := range steps {
				if len(s) == 0 || st.After >= s[len(s)-1].After {
					grown = append(grown, append(slices.Clone(s), st))
				}
			}
		}
		level = grown
		for _, s := range level {
			t, err := r.trial(ctx, s)
			if err != nil {
				return r.report, err
			}
			if !t.applied {
				r.report.Skipped++
				continue
			}
			r.record(t.findings)
		}
	}
	return r.report, nil
}

func (r *runner) record(fs []Finding) {
	for _, f := range fs {
		if !slices.ContainsFunc(r.report.Findings, func(g Finding) bool { return g.Kind == f.Kind }) {
			r.report.Findings = append(r.report.Findings, f)
		}
	}
}

func (r *runner) trial(ctx context.Context, schedule []Step) (out trial, err error) {
	r.report.Trials++
	alive := map[string]bool{} // every record created here; false once deleted
	updated := map[string]bool{}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		for id, ok := range alive {
			if ok && r.c.remove(cctx, id) != nil {
				r.report.Leaked = append(r.report.Leaked, id)
			}
		}
	}()
	var seeds []string
	for range r.c.cfg.Seeds {
		id, err := r.c.create(ctx)
		if err != nil {
			return out, err
		}
		if _, dup := alive[id]; dup {
			return out, fmt.Errorf("create returned id %s twice", id)
		}
		alive[id] = true
		seeds = append(seeds, id)
	}

	pages, werr := r.c.walk(ctx, nil)
	var order []string
	for i, p := range pages {
		for _, id := range p {
			if alive[id] {
				if out.first == 0 {
					out.first = i + 1
				}
				out.last = i + 1
				order = append(order, id)
			}
		}
	}
	if len(schedule) == 0 {
		if werr != nil && !errors.Is(werr, errLoop) {
			return out, werr
		}
		out.applied = true
		out.findings = judge(pages, seeds, alive, updated, werr, nil, nil)
		return out, nil
	}
	if werr != nil {
		return out, werr
	}

	var log []string
	pending := schedule
	hook := func(pages [][]string) (changed bool, err error) {
		for len(pending) > 0 && pending[0].After == len(pages) {
			line, ok, err := r.apply(ctx, pending[0].Op, pages, order, alive, updated)
			if err != nil {
				return changed, &mutationError{err}
			}
			if !ok {
				return changed, errSkip
			}
			changed = true
			log = append(log, fmt.Sprintf("%d|%s", len(pages), line))
			pending = pending[1:]
		}
		return changed, nil
	}
	pages, werr = r.c.walk(ctx, hook)
	if errors.Is(werr, errSkip) || (werr == nil && len(pending) > 0) {
		return out, nil
	}
	var se *StatusError
	var me *mutationError
	if werr != nil && !errors.Is(werr, errLoop) && (errors.As(werr, &me) || !errors.As(werr, &se)) {
		return out, werr
	}
	out.applied = true
	out.findings = judge(pages, seeds, alive, updated, werr, schedule, log)
	return out, nil
}

var errSkip = errors.New("schedule does not apply")

type mutationError struct{ error }

func (e *mutationError) Unwrap() error { return e.error }

func (r *runner) apply(ctx context.Context, op Op, pages [][]string, order []string, alive, updated map[string]bool) (string, bool, error) {
	if op == opCreate {
		id, err := r.c.create(ctx)
		if err != nil {
			return "", false, err
		}
		alive[id] = true
		return "create " + id, true, nil
	}
	seen := slices.Concat(pages...)
	target := ""
	switch op {
	case opDeleteHead, opUpdateHead:
		for _, id := range seen {
			if alive[id] {
				target = id
				break
			}
		}
	case opDeleteLast:
		if p := pages[len(pages)-1]; len(p) > 0 && alive[p[len(p)-1]] {
			target = p[len(p)-1]
		}
	case opDeleteNext, opUpdateNext:
		for _, id := range order {
			if alive[id] && !slices.Contains(seen, id) {
				target = id
				break
			}
		}
	}
	if target == "" {
		return "", false, nil
	}
	if op == opUpdateHead || op == opUpdateNext {
		updated[target] = true
		return fmt.Sprintf("update %s (%s)", target, op), true, r.c.update(ctx, target)
	}
	if err := r.c.remove(ctx, target); err != nil {
		return "", false, err
	}
	alive[target] = false
	return fmt.Sprintf("delete %s (%s)", target, op), true, nil
}

func judge(pages [][]string, seeds []string, alive, updated map[string]bool, werr error, schedule []Step, log []string) []Finding {
	count := map[string]int{}
	for _, id := range slices.Concat(pages...) {
		count[id]++
	}
	var lost, dup []string
	for _, id := range seeds {
		if alive[id] && count[id] == 0 {
			lost = append(lost, id)
		}
	}
	for id := range alive {
		if count[id] > 1 && !updated[id] {
			dup = append(dup, id)
		}
	}
	slices.Sort(dup)
	timeline := timeline(pages, log)
	var out []Finding
	add := func(kind string, ids []string, detail string) {
		out = append(out, Finding{Kind: kind, Schedule: schedule, IDs: ids, Detail: detail, Timeline: timeline})
	}
	if werr != nil {
		// An interrupted walk proves nothing about the pages it never reached.
		if errors.Is(werr, errLoop) {
			add("LOOP", nil, "the walk came back to a page it had already read")
		} else {
			add("ERROR", nil, werr.Error())
		}
	} else if len(lost) > 0 {
		add("LOST", lost, "")
	}
	if len(dup) > 0 {
		add("DUPLICATE", dup, "")
	}
	return out
}

// scan walks once without writing anything and reports what a single walk can prove.
func scan(ctx context.Context, c *Client, maxPages int) (rep Report, pages, items int, err error) {
	rep.Trials = 1
	errLimit := errors.New("page limit")
	read, werr := c.walk(ctx, func(pages [][]string) (bool, error) {
		if len(pages) >= maxPages {
			return false, errLimit
		}
		return false, nil
	})
	rep.Truncated = errors.Is(werr, errLimit)
	if rep.Truncated {
		werr = nil
	}
	if werr != nil && !errors.Is(werr, errLoop) {
		return rep, len(read), 0, werr
	}
	all := map[string]bool{}
	for _, p := range read {
		items += len(p)
		for _, id := range p {
			all[id] = true
		}
	}
	rep.Findings = judge(read, nil, all, nil, werr, nil, nil)
	return rep, len(read), items, nil
}

func timeline(pages [][]string, log []string) []string {
	var out []string
	for i, p := range pages {
		if len(out) >= 40 {
			return append(out, "...")
		}
		out = append(out, fmt.Sprintf("page %d -> [%s]", i+1, strings.Join(p, " ")))
		for _, l := range log {
			if text, ok := strings.CutPrefix(l, fmt.Sprintf("%d|", i+1)); ok {
				out = append(out, "  "+text)
			}
		}
	}
	return out
}
