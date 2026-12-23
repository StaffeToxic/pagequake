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
	"strings"
	"time"
)

const usage = `usage:
  pagequake run [-depth N] [-json] [-allow-remote] config.json
  pagequake demo [-addr 127.0.0.1:8099]

exit status: 0 no violation, 1 violation found, 2 could not run
`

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
	case "demo":
		addr := fs.String("addr", "127.0.0.1:8099", "listen address")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		fmt.Fprintf(stdout, "demo API on http://%s (offset, keyset, tie, anchor)\n", *addr)
		srv := &http.Server{Addr: *addr, Handler: demoHandler(newDemoStore(5)), ReadHeaderTimeout: 5 * time.Second}
		return fail(srv.ListenAndServe())
	case "run":
		depth := fs.Int("depth", 2, "maximum mutations per walk")
		asJSON := fs.Bool("json", false, "print the report as JSON")
		remote := fs.Bool("allow-remote", false, "allow creating and deleting records on a non-loopback host")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		if fs.NArg() != 1 || *depth < 0 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		cfg, err := loadConfig(fs.Arg(0))
		if err != nil {
			return fail(err)
		}
		if !cfg.isLoopback() && !*remote {
			return fail(fmt.Errorf("%s is not loopback: this creates and deletes records; pass -allow-remote if you own it", cfg.BaseURL))
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		rep, err := run(ctx, newClient(cfg), *depth)
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		} else {
			printReport(stdout, rep)
		}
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
	fmt.Fprint(stderr, usage)
	return 2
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
