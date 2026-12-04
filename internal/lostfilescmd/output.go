package lostfilescmd

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/inode64/glus/internal/buildinfo"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/lostfiles"
)

const (
	kibibyte  = 1024
	day       = 24 * time.Hour
	month     = 30 * day
	year      = 365 * day
	ageMonths = 2 * month
	ageYears  = 2 * year
	dateForm  = "2006-01-02 15:04"
	permForm  = 8
)

// output writes the events of a scan in one format. Writes go through a mutex, since heartbeats come from
// another goroutine.
type output struct {
	now    time.Time
	out    *bufio.Writer
	stderr io.Writer
	opts   *options
	mu     sync.Mutex
}

// record is one JSON line.
type record struct {
	Dir         *dirRecord     `json:"dir,omitempty"`
	Lost        map[string]int `json:"lost,omitempty"`
	Packages    *int           `json:"packages,omitempty"`
	MergedUsr   *bool          `json:"merged_usr,omitempty"`
	UID         *uint32        `json:"uid,omitempty"`
	GID         *uint32        `json:"gid,omitempty"`
	Size        *int64         `json:"size,omitempty"`
	Bytes       *int64         `json:"bytes,omitempty"`
	Visited     *int           `json:"visited,omitempty"`
	Pruned      *int           `json:"pruned,omitempty"`
	Skipped     *int           `json:"skipped,omitempty"`
	Errors      *int           `json:"errors,omitempty"`
	DurationMS  *int64         `json:"duration_ms,omitempty"`
	Type        string         `json:"type"`
	Version     string         `json:"version,omitempty"`
	Hostname    string         `json:"hostname,omitempty"`
	Root        string         `json:"root,omitempty"`
	Init        string         `json:"init,omitempty"`
	RulesDigest string         `json:"rules_digest,omitempty"`
	Kind        string         `json:"kind,omitempty"`
	Path        string         `json:"path,omitempty"`
	PathBytes   string         `json:"path_base64,omitempty"`
	Target      string         `json:"target,omitempty"`
	TargetBytes string         `json:"target_base64,omitempty"`
	Mode        string         `json:"mode,omitempty"`
	MTime       string         `json:"mtime,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	FSType      string         `json:"fstype,omitempty"`
	Error       string         `json:"error,omitempty"`
	Time        string         `json:"time,omitempty"`
	Hints       []string       `json:"hints,omitempty"`
	Incomplete  []string       `json:"incomplete,omitempty"`
	Installed   []string       `json:"installed,omitempty"`
	OpenBy      []process      `json:"open_by,omitempty"`
}

// process is a program that holds a lost path open.
type process struct {
	Exe      string   `json:"exe"`
	Script   string   `json:"script,omitempty"`
	Comm     string   `json:"comm"`
	Packages []string `json:"packages,omitempty"`
	PID      int      `json:"pid"`
}

type dirRecord struct {
	Newest  string `json:"newest,omitempty"`
	Bytes   int64  `json:"bytes"`
	Entries int    `json:"entries"`
	Partial bool   `json:"partial,omitempty"`
}

func scan(ctx context.Context, scanner *lostfiles.Scanner, opts *options, out *bufio.Writer, stderr io.Writer) int {
	start := time.Now()
	printer := &output{now: start, out: out, stderr: stderr, opts: opts, mu: sync.Mutex{}}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if opts.json {
		err := printer.header(scanner.Info())
		if err != nil {
			return cli.ExitIncomplete
		}
	}

	stopHeartbeat := printer.heartbeat(ctx, cancel)

	summary, err := scanner.Scan(ctx, opts.paths, printer.event)

	stopHeartbeat()

	if err != nil {
		summary.Incomplete = append(summary.Incomplete, err.Error())
	}

	writeErr := printer.summary(summary, time.Since(start))

	switch {
	case writeErr != nil || len(summary.Incomplete) > 0:
		return cli.ExitIncomplete
	case total(summary.Lost) > 0:
		return cli.ExitFound
	default:
		return cli.ExitOK
	}
}

func total(counts map[lostfiles.Type]int) int {
	sum := 0
	for _, count := range counts {
		sum += count
	}

	return sum
}

// heartbeat writes a line at the requested interval until the returned function is called. A heartbeat that
// cannot be written, as when the SSH connection that reads the output is gone, cancels the scan.
func (o *output) heartbeat(ctx context.Context, cancel context.CancelFunc) func() {
	if o.opts.heartbeat <= 0 {
		return func() {}
	}

	done := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		ticker := time.NewTicker(o.opts.heartbeat)
		defer ticker.Stop()

		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				var beat record

				beat.Type, beat.Time = "heartbeat", now.UTC().Format(time.RFC3339)

				err := o.writeRecord(beat, true)
				if err != nil {
					cancel()

					return
				}
			}
		}
	}()

	return func() {
		close(done)
		<-finished
	}
}

func (o *output) header(info lostfiles.Info) error {
	packages, merged := info.Stats.Packages, info.MergedUsr

	var header record

	header.Type, header.Version, header.Root, header.Init = "header", buildinfo.Line(), o.opts.root, info.Init
	header.RulesDigest, header.Packages, header.MergedUsr = info.RulesDigest, &packages, &merged
	header.Installed = info.Installed
	header.Time = o.now.UTC().Format(time.RFC3339)

	if o.opts.root == "/" {
		hostname, err := os.Hostname()
		if err == nil {
			header.Hostname = hostname
		}
	}

	return o.writeRecord(header, false)
}

// event writes one scan event in the chosen format.
func (o *output) event(event lostfiles.Event) error {
	if o.opts.json {
		return o.writeRecord(eventRecord(event), false)
	}

	switch event.Kind {
	case lostfiles.EventLost:
		return o.writeLost(event)
	case lostfiles.EventPruned:
		if o.opts.long {
			return o.write("pruned  " + cli.Quote(event.Path) + "  # " + event.Reason + "\n")
		}

		return o.note("covered " + cli.Quote(event.Path) + " (" + event.Reason + ")")
	case lostfiles.EventSkippedMount:
		return o.note("skipped " + cli.Quote(event.Path) + " (" + event.Reason + " mount)")
	case lostfiles.EventError:
		return o.note(event.Err.Error())
	default:
		return nil
	}
}

func (o *output) writeLost(event lostfiles.Event) error {
	name := event.Path
	if event.Type == lostfiles.TypeDir && !o.opts.null {
		name += "/"
	}

	switch {
	case o.opts.null:
		return o.write(name + "\x00")
	case !o.opts.long:
		return o.write(cli.Quote(name) + "\n")
	}

	line := fmt.Sprintf("%-7s %s %8s  %-16s  %s", event.Type, event.Info.Mode().String(), o.size(event),
		o.when(event), cli.Quote(name))

	if event.Target != "" {
		line += " -> " + cli.Quote(event.Target)
	}

	if event.Dir != nil {
		line += fmt.Sprintf("  (%d entries)", event.Dir.Entries)
	}

	if len(event.Hints) > 0 {
		line += "  # " + strings.Join(event.Hints, ", ")
	}

	return o.write(line + "\n")
}

func (o *output) size(event lostfiles.Event) string {
	var bytes int64

	switch {
	case event.Dir != nil:
		bytes = event.Dir.Bytes
	case event.Type == lostfiles.TypeFile:
		bytes = event.Info.Size()
	default:
		return "-"
	}

	if !o.opts.human {
		return strconv.FormatInt(bytes, 10)
	}

	return human(bytes)
}

func (o *output) when(event lostfiles.Event) string {
	modified := modifiedOf(event)
	if o.opts.age {
		return age(o.now.Sub(modified))
	}

	return modified.Format(dateForm)
}

func (o *output) summary(summary lostfiles.Summary, elapsed time.Duration) error {
	if o.opts.json {
		lost := map[string]int{}
		for kind, count := range summary.Lost {
			lost[kind.String()] = count
		}

		milliseconds := elapsed.Milliseconds()

		var totals record

		totals.Type, totals.Lost, totals.Bytes, totals.Visited = "summary", lost, &summary.Bytes, &summary.Visited
		totals.Pruned, totals.Skipped, totals.Errors = &summary.Pruned, &summary.Skipped, &summary.Errors
		totals.Incomplete, totals.DurationMS = summary.Incomplete, &milliseconds

		return o.writeRecord(totals, false)
	}

	for _, reason := range summary.Incomplete {
		err := o.note("incomplete: " + reason)
		if err != nil {
			return err
		}
	}

	if !o.opts.summary {
		return nil
	}

	return o.note(summaryText(summary, elapsed))
}

func summaryText(summary lostfiles.Summary, elapsed time.Duration) string {
	kinds := make([]lostfiles.Type, 0, len(summary.Lost))
	for kind := range summary.Lost {
		kinds = append(kinds, kind)
	}

	slices.Sort(kinds)

	counts := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		counts = append(counts, fmt.Sprintf("%d %s", summary.Lost[kind], kind))
	}

	if len(counts) == 0 {
		counts = append(counts, "nothing")
	}

	return fmt.Sprintf("lost: %s (%s); visited %d, covered %d, skipped mounts %d, unreadable %d, in %s",
		strings.Join(counts, ", "), human(summary.Bytes), summary.Visited, summary.Pruned, summary.Skipped,
		summary.Errors, elapsed.Round(time.Millisecond))
}

func eventRecord(event lostfiles.Event) record {
	var entry record

	entry.Type = event.Kind.String()
	entry.Path, entry.PathBytes = jsonPath(event.Path)

	switch event.Kind {
	case lostfiles.EventLost:
		describeLost(&entry, event)
	case lostfiles.EventPruned:
		entry.Reason = event.Reason
	case lostfiles.EventSkippedMount:
		entry.FSType = event.Reason
	case lostfiles.EventError:
		entry.Error = event.Err.Error()
	}

	return entry
}

func describeLost(entry *record, event lostfiles.Event) {
	entry.Kind = event.Type.String()
	entry.Hints = event.Hints

	for _, holder := range event.OpenBy {
		entry.OpenBy = append(entry.OpenBy, process{
			Exe: holder.Exe, Script: holder.Script, Comm: holder.Comm, Packages: holder.Packages, PID: holder.PID,
		})
	}

	entry.Target, entry.TargetBytes = jsonPath(event.Target)
	entry.Mode = "0" + strconv.FormatUint(uint64(event.Info.Mode().Perm()), permForm)
	entry.MTime = event.Info.ModTime().UTC().Format(time.RFC3339)

	if event.Type == lostfiles.TypeFile {
		size := event.Info.Size()
		entry.Size = &size
	}

	stat, isStat := event.Info.Sys().(*syscall.Stat_t)
	if isStat {
		entry.UID, entry.GID = &stat.Uid, &stat.Gid
	}

	if event.Dir != nil {
		entry.Dir = &dirRecord{
			Newest: "", Bytes: event.Dir.Bytes, Entries: event.Dir.Entries, Partial: event.Dir.Partial,
		}
		if !event.Dir.Newest.IsZero() {
			entry.Dir.Newest = event.Dir.Newest.UTC().Format(time.RFC3339)
		}
	}
}

// jsonPath spells a path for JSON, which holds only UTF-8: a path that is not also comes as base64 of its bytes.
func jsonPath(name string) (string, string) {
	if utf8.ValidString(name) {
		return name, ""
	}

	return strings.ToValidUTF8(name, "�"), base64.StdEncoding.EncodeToString([]byte(name))
}

func (o *output) writeRecord(entry record, flush bool) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode %s: %w", entry.Type, err)
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	_, err = o.out.Write(append(line, '\n'))
	if err == nil && flush {
		err = o.out.Flush()
	}

	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}

	return nil
}

func (o *output) write(text string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	_, err := o.out.WriteString(text)
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}

	return nil
}

// note writes a message on standard error, after what is pending on standard output.
func (o *output) note(text string) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	err := o.out.Flush()
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}

	_, err = io.WriteString(o.stderr, "glus lostfiles: "+text+"\n")
	if err != nil && !errors.Is(err, os.ErrClosed) {
		return fmt.Errorf("write messages: %w", err)
	}

	return nil
}

func human(bytes int64) string {
	if bytes < kibibyte {
		return strconv.FormatInt(bytes, 10)
	}

	value := float64(bytes)
	unit := 0

	for value >= kibibyte && unit < len("KMGTPE") {
		value /= kibibyte
		unit++
	}

	return strconv.FormatFloat(value, 'f', 1, 64) + string("KMGTPE"[unit-1])
}

// modifiedOf is the time of the last change of a lost path: for a directory, of anything below it.
func modifiedOf(event lostfiles.Event) time.Time {
	if event.Dir != nil && event.Dir.Newest.After(event.Info.ModTime()) {
		return event.Dir.Newest
	}

	return event.Info.ModTime()
}

func age(elapsed time.Duration) string {
	switch {
	case elapsed < time.Hour:
		return strconv.Itoa(int(elapsed.Minutes())) + "m"
	case elapsed < day:
		return strconv.Itoa(int(elapsed.Hours())) + "h"
	case elapsed < ageMonths:
		return strconv.Itoa(int(elapsed/day)) + "d"
	case elapsed < ageYears:
		return strconv.Itoa(int(elapsed/month)) + "mo"
	default:
		return strconv.Itoa(int(elapsed/year)) + "y"
	}
}
