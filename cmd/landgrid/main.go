// Command landgrid shows the land registry at work.
//
//	landgrid demo                       print a guided run and stop
//	landgrid serve                      map page and JSON API on this machine
//	landgrid serve -journal land.jsonl  the same, kept in a file
//	landgrid verify land.jsonl          replay a journal file and check it
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/enoraminc/landgrid/geo"
	"github.com/enoraminc/landgrid/internal/web"
	"github.com/enoraminc/landgrid/registry"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "landgrid:", err)
		}
		os.Exit(1)
	}
}

const usage = "usage: landgrid demo | landgrid serve [-port 8080] [-journal file] | landgrid verify file"

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "demo":
		return demo(out)
	case "serve":
		flags := flag.NewFlagSet("serve", flag.ContinueOnError)
		port := flags.String("port", "8080", "port on 127.0.0.1")
		journal := flags.String("journal", "", "journal file; without it nothing is kept")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return serve(ctx, *port, *journal, out)
	case "verify":
		if len(args) == 2 {
			return verify(args[1], out)
		}
	}
	return errors.New(usage)
}

func serve(ctx context.Context, port, journal string, out io.Writer) (err error) {
	r := registry.New()
	if journal != "" {
		if r, err = registry.Open(journal); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, r.Close()) }()
		if name := r.CutOff(); name != "" {
			fmt.Fprintf(out, "the last entry was cut off and is not in the register; what was left of it is in %s\n", name)
		}
	}
	// Only this machine can connect, because the API has no sign-in.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "http://%s\n", l.Addr())
	s := &http.Server{
		Handler:           web.Handler(r),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	done := make(chan error, 1)
	go func() {
		<-ctx.Done()
		last, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done <- s.Shutdown(last)
	}()
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-done
}

func verify(path string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := registry.Read(f)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%d entries, %d active parcels, head %s\n", len(r.Journal()), len(r.Active()), r.Head())
	return nil
}

// plot is a rectangle in the open Atlantic, on a grid of 0.0001 degrees.
func plot(x, y, w, h float64) geo.Polygon {
	at := func(x, y float64) [2]float64 { return [2]float64{-30 + x*1e-4, 45 + y*1e-4} }
	p, err := geo.New([][][2]float64{{at(x, y), at(x+w, y), at(x+w, y+h), at(x, y+h), at(x, y)}})
	if err != nil {
		panic(err)
	}
	return p
}

func demo(out io.Writer) error {
	r := registry.New()
	say := func(format string, a ...any) { fmt.Fprintf(out, format+"\n", a...) }
	var failed error
	check := func(err error) { failed = errors.Join(failed, err) }
	refused := func(what string, err error) {
		if err == nil {
			check(fmt.Errorf("%s was accepted", what))
			return
		}
		say("  refused: %v", err)
	}

	say("Ann registers two parcels for Oak Farm that share a fence")
	a, err := r.Register("ann", "Oak Farm", "deed 101", plot(0, 0, 10, 10))
	check(err)
	b, err := r.Register("ann", "Oak Farm", "deed 102", plot(10, 0, 10, 10))
	check(err)
	say("  %s  %.2f m²", a.ID, a.AreaSqM)
	say("  %s  %.2f m²", b.ID, b.AreaSqM)

	say("Bob claims ground across both")
	_, err = r.Register("bob", "Elm Farm", "deed 201", plot(5, 5, 10, 10))
	refused("an overlapping claim", err)

	say("Ann divides %s but leaves out a strip", b.ID)
	_, err = r.Subdivide("ann", b.ID, []geo.Polygon{plot(10, 0, 4, 10), plot(15, 0, 5, 10)})
	refused("a subdivision with a gap", err)

	say("Ann divides %s into two parts that fit", b.ID)
	parts, err := r.Subdivide("ann", b.ID, []geo.Polygon{plot(10, 0, 5, 10), plot(15, 0, 5, 10)})
	check(err)
	if failed != nil {
		return failed
	}
	for _, p := range parts {
		say("  %s  %.2f m²", p.ID, p.AreaSqM)
	}

	say("Ann asks to transfer %s to Elm Farm and tries to approve it herself", parts[1].ID)
	t, err := r.RequestTransfer("ann", parts[1].ID, "Elm Farm", "deed 202")
	check(err)
	_, err = r.Approve("ann", t.ID)
	refused("approving your own request", err)

	say("Bob approves it")
	_, err = r.Approve("bob", t.ID)
	check(err)

	say("Ann merges %s and %s", a.ID, parts[0].ID)
	_, err = r.Merge("ann", []string{a.ID, parts[0].ID}, "deed 103")
	check(err)

	say("\nActive parcels")
	for _, p := range r.Active() {
		say("  %s  %-8s  %-8s  %8.2f m²  from %v", p.ID, p.Owner, p.Title, p.AreaSqM, p.Parents)
	}
	say("\nJournal")
	for _, e := range r.Journal() {
		what := fmt.Sprintf("%v → %v", e.Parcels, e.Created)
		if e.Transfer != "" {
			what = e.Transfer
		}
		say("  %d  %-16s  %-3s  %s", e.Seq, e.Op, e.By, what)
	}
	return failed
}
