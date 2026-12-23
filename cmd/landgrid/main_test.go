package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The README shows this output, so it must stay true.
func TestDemoMatchesTheReadme(t *testing.T) {
	var out strings.Builder
	if err := run([]string{"demo"}, &out); err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "```text\n"+out.String()+"```") {
		t.Errorf("README.md does not show the output of the demo:\n%s", out.String())
	}
}

// The API has no sign-in, so it must never listen beyond this machine.
func TestServeListensOnThisMachineOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "land.jsonl")
	if err := os.WriteFile(path, []byte(`{"seq":1,"at":"20`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	in, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := serve(ctx, "0", path, out)
		out.CloseWithError(errors.Join(io.EOF, err))
		done <- err
	}()
	var address string
	var said []string
	for lines := bufio.NewScanner(in); address == "" && lines.Scan(); {
		said = append(said, lines.Text())
		if strings.HasPrefix(lines.Text(), "http://") {
			address = lines.Text()
		}
	}
	if !strings.HasPrefix(address, "http://127.0.0.1:") {
		t.Fatalf("listens on %q", address)
	}
	if text := strings.Join(said, "\n"); !strings.Contains(text, path+".cut-off-") {
		t.Errorf("nothing was said about the entry that was cut off:\n%s", text)
	}
	res, err := http.Get(address + "/api/parcels")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("got %s", res.Status)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestVerify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "land.jsonl")
	var out strings.Builder
	if err := run([]string{"verify", path}, &out); err == nil {
		t.Error("a missing file was accepted")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("verify created a file")
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", path}, &out); err == nil {
		t.Error("a file with a false entry was accepted")
	}
	for _, args := range [][]string{nil, {"verify"}, {"fly"}} {
		if err := run(args, &out); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}
