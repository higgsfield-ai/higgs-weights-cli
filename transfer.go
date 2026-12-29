package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/term"
)

type result struct {
	Code          string   `json:"code"`
	Revision      string   `json:"revision"`
	Path          string   `json:"path"`
	Files         int      `json:"files"`
	Bytes         int64    `json:"bytes"`
	FilesVerified int      `json:"files_verified"`
	BytesVerified int64    `json:"bytes_verified"`
	Remaining     int64    `json:"bytes_remaining"`
	Available     uint64   `json:"bytes_available"`
	Retryable     bool     `json:"retryable"`
	Pending       []string `json:"pending,omitempty"`
}
type download struct {
	client        *apiClient
	workspace     *workspace
	result        result
	slots         chan struct{}
	received      atomic.Int64
	verified      atomic.Int64
	verifiedBytes atomic.Int64
}
type transfer struct {
	*download
	file *partial
}

func (t *transfer) receive(ctx context.Context, response *http.Response, start, end int64) error {
	defer response.Body.Close()
	file := t.file.state.File
	if response.StatusCode == 412 || response.StatusCode == 416 || response.Header.Get("ETag") != "" && response.Header.Get("ETag") != file.ETag {
		return t.client.diagnose(ctx, t.result.Revision, file)
	}
	length := end - start + 1
	contentRange := fmt.Sprintf("bytes %d-%d/%d", start, end, file.Size)
	if response.StatusCode != 206 || response.Header.Get("Content-Range") != contentRange || response.ContentLength >= 0 && response.ContentLength != length || response.Header.Get("Content-Encoding") != "" && response.Header.Get("Content-Encoding") != "identity" {
		return integrity("Unexpected byte range response for " + file.Path)
	}
	buffer := make([]byte, 256<<10)
	offset := start
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := response.Body.Read(buffer)
		if n > 0 {
			if offset+int64(n) > end+1 {
				return integrity("Oversize range response.")
			}
			if _, writeErr := t.file.output.WriteAt(buffer[:n], offset); writeErr != nil {
				return disk("Could not write to disk. Check free space.")
			}
			offset += int64(n)
		}
		if err == io.EOF && offset == end+1 {
			return nil
		}
		if err != nil {
			return network()
		}
	}
}
func (t *transfer) fetch(ctx context.Context, index int) error {
	start, end := t.file.span(index)
	var ticket *signedRange
	refreshed := false
	for attempt := 0; attempt < 5; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ticket == nil {
			var err error
			ticket, err = t.sign(ctx, index)
			if err != nil {
				return err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ticket.URL, nil)
		if err != nil {
			return integrity("Invalid Cloudflare request.")
		}
		for name, value := range ticket.Headers {
			req.Header.Set(name, value)
		}
		response, err := t.client.storage.Do(req)
		retry := ""
		if err == nil {
			switch {
			case response.StatusCode == http.StatusForbidden:
				body, readErr := bounded(response.Body, 32)
				response.Body.Close()
				if refreshed || readErr != nil || !bytes.Equal(bytes.TrimSpace(body), []byte("expired")) {
					return fail(5, "STORAGE_DENIED", "Cloudflare denied this range (HTTP 403). Check download access.")
				}
				ticket = nil
				refreshed = true
				continue
			case transient(response.StatusCode):
				retry = response.Header.Get("Retry-After")
				response.Body.Close()
			default:
				err = t.receive(ctx, response, start, end)
				if err == nil {
					if err = t.workspace.commit(t.file, index); err != nil {
						return err
					}
					t.received.Add(end - start + 1)
					return nil
				}
				if codeOf(err) != "TRANSFER_FAILED" {
					return err
				}
			}
		}
		if attempt < 4 {
			if err = waitRetry(ctx, attempt, retry); err != nil {
				return err
			}
		}
	}
	return network()
}
func (d *download) one(ctx context.Context, p *partial, cancel context.CancelCauseFunc) error {
	if err := d.workspace.prepare(p); err != nil {
		return err
	}
	defer p.output.Close()
	t := transfer{download: d, file: p}
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(4, cap(d.slots), len(p.state.Done)) {
		workers.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= len(p.state.Done) {
					return
				}
				if p.state.Done[index] {
					continue
				}
				select {
				case d.slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				err := t.fetch(ctx, index)
				if err != nil {
					cancel(err)
				}
				<-d.slots
				if err != nil {
					return
				}
			}
		})
	}
	workers.Wait()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err := d.workspace.publish(ctx, p); err != nil {
		return err
	}
	d.verified.Add(1)
	d.verifiedBytes.Add(p.state.File.Size)
	return nil
}
func (d *download) progress(ctx context.Context) {
	interval := 10 * time.Second
	interactive := term.IsTerminal(int(os.Stderr.Fd()))
	if interactive {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-ticker.C:
			loaded := d.received.Load()
			speed := float64(loaded) / time.Since(start).Seconds()
			eta := "—"
			if speed > 0 {
				eta = (time.Duration(float64(d.result.Remaining-loaded)/speed) * time.Second).String()
			}
			suffix := "\n"
			if interactive {
				suffix = "\033[K\r"
			}
			fmt.Fprintf(os.Stderr, "%d/%d files verified · %d/%d bytes on disk · %.1f MiB/s · ETA %s%s", int64(d.result.FilesVerified)+d.verified.Load(), d.result.Files, d.result.Bytes-d.result.Remaining+loaded, d.result.Bytes, speed/(1<<20), eta, suffix)
		case <-ctx.Done():
			if interactive {
				fmt.Fprint(os.Stderr, "\r\033[K")
			}
			return
		}
	}
}
func (d *download) run(ctx context.Context, jobs []*partial, verbose bool) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var progress sync.WaitGroup
	if verbose {
		progress.Go(func() { d.progress(ctx) })
	}
	var workers sync.WaitGroup
	var next atomic.Int64
	for range min(len(jobs), cap(d.slots)) {
		workers.Go(func() {
			for ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= len(jobs) {
					return
				}
				if err := d.one(ctx, jobs[index], cancel); err != nil {
					cancel(err)
					return
				}
			}
		})
	}
	workers.Wait()
	err := context.Cause(ctx)
	cancel(nil)
	progress.Wait()
	return err
}
func (c *apiClient) download(ctx context.Context, o options) error {
	w := new(workspace)
	defer w.close()
	if err := w.open(o.directory, true); err != nil {
		return err
	}
	m, err := c.tree(ctx, o, w.pinned)
	if err != nil {
		return err
	}
	if !o.dry {
		w = new(workspace)
		defer w.close()
		if err = w.open(o.directory, false); err != nil {
			return err
		}
		if w.pinned != "" && w.pinned != m.Revision {
			return invalid("The pinned revision changed. Retry or use another --local-dir.")
		}
	}
	report := result{Code: "OK", Path: w.dir, Revision: m.Revision, Files: m.Count, Bytes: m.Bytes}
	if len(m.Files) == 1 {
		report.Path = filepath.Join(w.dir, m.Files[0].Path)
	}
	var jobs []*partial
	for _, file := range m.Files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p, err := w.inspect(ctx, file, m.Revision)
		if err != nil {
			return err
		}
		if p == nil {
			report.FilesVerified++
			report.BytesVerified += file.Size
			continue
		}
		jobs = append(jobs, p)
		report.Pending = append(report.Pending, file.Path)
		report.Remaining += p.remaining()
	}
	report.Available, err = w.freeSpace()
	if err != nil {
		return err
	}
	verbose := !o.quiet && !o.machine
	if verbose {
		fmt.Fprintf(os.Stderr, "%s %s → %s\n%d files · %d bytes · %d verified · %d bytes left · %d bytes free\n", o.displayName(), m.Revision, w.dir, report.Files, report.Bytes, report.FilesVerified, report.Remaining, report.Available)
		if o.dry {
			for _, p := range jobs {
				fmt.Fprintf(os.Stderr, "%12d  %s\n", p.remaining(), p.state.File.Path)
			}
		}
	}
	if !o.dry {
		if uint64(report.Remaining) > report.Available {
			return disk("Insufficient space for the selected files.")
		}
		if w.pinned == "" {
			if err = w.save(stateDir+"/release", map[string]string{"revision": m.Revision}); err != nil {
				return err
			}
		}
		d := download{client: c, workspace: w, result: report, slots: make(chan struct{}, o.workers)}
		if err = d.run(ctx, jobs, verbose); err != nil {
			return err
		}
		report.Pending = nil
		report.Remaining = 0
		report.FilesVerified += int(d.verified.Load())
		report.BytesVerified += d.verifiedBytes.Load()
		if verbose {
			fmt.Fprintf(os.Stderr, "Verified %d files (%d bytes).\n", report.FilesVerified, report.BytesVerified)
		}
	}
	if o.machine {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if !o.dry {
		fmt.Println(report.Path)
	}
	return nil
}
