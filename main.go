// Command pagequake checks whether a live paginated API loses or repeats records
// when the collection changes between two page requests.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"time"
)

const usage = `usage:
  pagequake run  [-depth N] [-format F] [-allow-remote] config.json   create, update and delete records between pages
  pagequake scan [-max-pages N] [-format F] config.json               read-only: walk once, report repeats and loops
  pagequake demo [-addr 127.0.0.1:8099]                               serve a sample API
  pagequake version                                                   print the version

F is text, json or markdown
exit status: 0 no violation, 1 violation found, 2 could not run
`

// version is set by the release build. A binary from "go install" reports its module version instead.
var version string

func versionText() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func main() { os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr)) }

func cli(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fail := func(err error) int {
		fmt.Fprintln(stderr, "pagequake:", err)
		return 2
	}
	switch args[0] {
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, "pagequake", versionText())
		return 0
	case "demo":
		addr := fs.String("addr", "127.0.0.1:8099", "listen address")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		fmt.Fprintf(stdout, "demo API on http://%s (offset, keyset, tie, anchor, recent)\n", *addr)
		srv := &http.Server{Addr: *addr, Handler: demoHandler(newDemoStore(5)), ReadHeaderTimeout: 5 * time.Second}
		return fail(srv.ListenAndServe())
	case "run", "scan":
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}

	format := fs.String("format", "text", "text, json or markdown")
	asJSON := fs.Bool("json", false, "same as -format json")
	depth, maxPages, remote := new(int), new(int), new(bool)
	if args[0] == "run" {
		fs.IntVar(depth, "depth", 2, "maximum mutations per walk")
		fs.BoolVar(remote, "allow-remote", false, "allow writing to a non-loopback host")
	} else {
		fs.IntVar(maxPages, "max-pages", 1000, "stop after this many pages")
	}
	if fs.Parse(args[1:]) != nil {
		return 2
	}
	if *asJSON {
		*format = "json"
	}
	print, ok := printers[*format]
	if fs.NArg() != 1 || *depth < 0 || !ok {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cfg, err := loadConfig(fs.Arg(0))
	if err != nil {
		return fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var rep Report
	if args[0] == "scan" {
		var pages, items int
		rep, pages, items, err = scan(ctx, newClient(cfg), *maxPages)
		fmt.Fprintf(stderr, "read %d items in %d pages\n", items, pages)
		if rep.Truncated {
			fmt.Fprintln(stderr, "pagequake: stopped at -max-pages; the rest was not checked")
		}
	} else {
		if err := cfg.checkWritable(); err != nil {
			return fail(err)
		}
		if !cfg.isLoopback() && !*remote {
			return fail(fmt.Errorf("%s is not loopback: this creates and deletes records; pass -allow-remote if you own it", cfg.BaseURL))
		}
		rep, err = run(ctx, newClient(cfg), *depth)
	}
	print(stdout, rep)
	if len(rep.Leaked) > 0 {
		fmt.Fprintln(stderr, "pagequake: could not delete:", strings.Join(rep.Leaked, " "))
	}
	if err != nil {
		return fail(err)
	}
	if len(rep.Findings) > 0 {
		return 1
	}
	return 0
}

var printers = map[string]func(io.Writer, Report){"text": printReport, "json": printJSON, "markdown": printMarkdown}

func printJSON(w io.Writer, rep Report) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

// printMarkdown suits $GITHUB_STEP_SUMMARY and pull request comments.
func printMarkdown(w io.Writer, rep Report) {
	fmt.Fprintln(w, "## pagequake")
	fmt.Fprintf(w, "\n%d walks, %d kinds of violation\n", rep.Trials, len(rep.Findings))
	for _, f := range rep.Findings {
		fmt.Fprintf(w, "\n### %s\n\n~~~text\n%s\n~~~\n", f.Kind, strings.Join(f.Timeline, "\n"))
	}
}

func printReport(w io.Writer, rep Report) {
	for _, f := range rep.Findings {
		fmt.Fprintf(w, "%s  %s%s\n", f.Kind, strings.Join(f.IDs, " "), f.Detail)
		if len(f.Schedule) == 0 {
			fmt.Fprintln(w, "  no mutation needed")
		}
		for _, l := range f.Timeline {
			fmt.Fprintln(w, "  "+l)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "%d walks tried, %d not applicable, %d kinds of violation\n", rep.Trials, rep.Skipped, len(rep.Findings))
}
