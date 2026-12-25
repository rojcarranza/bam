package bamboo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
)

var _ provider.Provider = (*Client)(nil)

// logMax is how many log entries one read asks for. Bamboo 12 ignores the
// logEntries[start:end] range and start-index, and answers max-result with
// the LAST entries; asking for more than the log holds returns all of it,
// whichever end a server counts from. The offset is then applied here.
var logMax = 100000

// logStep is how many entries a read from an offset asks for first: a
// followed log gains tens of lines between two reads, not a whole log.
var logStep = 200

// customRevisionReason is Bamboo's triggerReason for a build queued with
// customRevision. Any other reason means the server ignored the parameter.
const customRevisionReason = "Custom revision build"

type queueDTO struct {
	PlanKey        string `json:"planKey"`
	BuildNumber    int    `json:"buildNumber"`
	BuildResultKey string `json:"buildResultKey"`
	TriggerReason  string `json:"triggerReason"`
}

// Trigger queues a build. Variables travel in the form body so their values
// never appear in a URL or an access log. When a revision is asked for and
// the answer's trigger reason shows Bamboo ignored it, Trigger returns the
// queued build together with an error wrapping errs.ErrUnsupported, so the
// caller can stop the build.
func (c *Client) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	form := url.Values{}
	secret := map[string]bool{}
	for k, v := range req.Variables {
		key := "bamboo.variable." + k
		form.Set(key, v)
		if req.Secret[k] {
			secret[key] = true
		}
	}
	query := url.Values{"executeAllStages": {"true"}}
	if req.Revision != "" {
		query.Set("customRevision", req.Revision)
	}
	body, err := c.do(ctx, request{
		method: http.MethodPost,
		path:   api + "/queue/" + url.PathEscape(req.PlanKey),
		query:  query,
		form:   form,
		secret: secret,
	})
	if err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			return provider.Build{}, c.notFoundAs(err, "plan", req.PlanKey, "bam plan list")
		}
		var e *errs.Error
		if errors.As(err, &e) && e.Kind == errs.KindBamboo && !unanswered(err) {
			e.What = "could not start build of " + req.PlanKey
		}
		return provider.Build{}, err
	}
	var q queueDTO
	if err := json.Unmarshal(body, &q); err != nil || q.BuildResultKey == "" {
		return provider.Build{}, errs.Bamboof("unexpected response when starting %s", req.PlanKey).
			Wrap(errors.Join(provider.ErrNoAnswer, err))
	}
	planKey := q.PlanKey
	if planKey == "" {
		planKey = req.PlanKey
	}
	b := provider.Build{Key: q.BuildResultKey, URL: c.URL(q.BuildResultKey), PlanKey: planKey,
		Number: q.BuildNumber, State: provider.StateQueued, Reason: plainReason(q.TriggerReason)}
	if req.Revision != "" && q.TriggerReason != customRevisionReason {
		return b, errs.Bamboof("Bamboo ignored the revision").Wrap(errs.ErrUnsupported)
	}
	return b, nil
}

// StopBuild stops a queued or running build.
func (c *Client) StopBuild(ctx context.Context, key string) error {
	caps := c.fresh(ctx)
	unsupported := errs.Bamboof("stopping builds is not supported on %s", c.base.Host).Wrap(errs.ErrUnsupported)
	if caps.Stop == "no" {
		return unsupported
	}
	err := c.dequeue(ctx, key)
	switch {
	case err == nil:
		if caps.Stop == "" {
			c.learn(ctx, func(cp *Capabilities) { cp.Stop = "yes" })
		}
		return nil
	case statusOf(err) == http.StatusMethodNotAllowed || statusOf(err) == http.StatusNotImplemented:
		c.learn(ctx, func(cp *Capabilities) { cp.Stop = "no" })
		return unsupported
	case statusOf(err) == http.StatusNotFound:
		// Bamboo Data Center takes a JOB result key here, not the
		// plan-level build key: "Plan PROJ-BUILD is not of type
		// ...ImmutableJob". Stop every job of the build instead.
		stopped, jobErr := c.stopJobs(ctx, key)
		if jobErr != nil {
			return jobErr
		}
		if stopped {
			if caps.Stop == "" {
				c.learn(ctx, func(cp *Capabilities) { cp.Stop = "yes" })
			}
			return nil
		}
		return c.notFoundAs(err, "queued or running build", key, "bam build show "+key)
	default:
		return c.notFoundAs(err, "queued or running build", key, "bam build show "+key)
	}
}

func (c *Client) dequeue(ctx context.Context, key string) error {
	_, err := c.do(ctx, request{method: http.MethodDelete, path: api + "/queue/" + url.PathEscape(key)})
	return err
}

// CannotRestart reports whether an earlier RestartBuild learned that this
// Bamboo refuses restarts. It makes no request.
func (c *Client) CannotRestart(context.Context) bool {
	return c.known().CannotRestart(c.now())
}

// CannotStop reports whether an earlier StopBuild learned that this Bamboo
// refuses to stop builds. It makes no request.
func (c *Client) CannotStop(context.Context) bool {
	return c.known().CannotStop(c.now())
}

// known is the capabilities with no request: none when this process has
// already seen the server run another version than they were learned from.
func (c *Client) known() Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version != "" && c.version != c.caps.Version {
		return Capabilities{}
	}
	return c.caps
}

// unanswered reports whether Bamboo itself never answered the write, so it
// cannot be said to have refused it.
func unanswered(err error) bool {
	return errors.Is(err, provider.ErrNotSent) || errors.Is(err, provider.ErrNoAnswer)
}

// RestartBuild asks Bamboo to run a finished build's failed jobs again, in
// the same build (PUT queue/{key}). Whether the server can is learned the
// first time, like stopping a build.
func (c *Client) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	caps := c.fresh(ctx)
	unsupported := errs.Bamboof("this Bamboo cannot restart a build over REST").
		WithTry("bam open " + key + ", then rerun it from Bamboo's web UI").Wrap(errs.ErrUnsupported)
	if caps.Rerun == "no" {
		return provider.Build{}, unsupported
	}
	// ctx may outlive the interrupt, which can have come during the version
	// read above: a restart not yet sent stays unsent.
	if err := provider.RetryUntil(ctx).Err(); err != nil {
		return provider.Build{}, fmt.Errorf("%w: %w", provider.ErrNotSent, err)
	}
	body, err := c.do(ctx, request{
		method: http.MethodPut,
		path:   api + "/queue/" + url.PathEscape(key),
		query:  url.Values{"executeAllStages": {"true"}},
	})
	switch {
	case err == nil:
	case statusOf(err) == http.StatusMethodNotAllowed || statusOf(err) == http.StatusNotImplemented:
		c.learn(ctx, func(cp *Capabilities) { cp.Rerun = "no" })
		return provider.Build{}, unsupported
	case errors.Is(err, errs.ErrNotFound):
		return provider.Build{}, c.notFoundAs(err, "build", key, "bam build show "+key)
	default:
		var e *errs.Error
		if errors.As(err, &e) && e.Kind == errs.KindBamboo && !unanswered(err) {
			e.What = "Bamboo would not restart " + key
		}
		return provider.Build{}, err
	}
	// Any 2xx means Bamboo took the restart; Service.Restart's poll is what
	// confirms it. The answer's shape is not relied on: a body without a
	// build key still names the same build.
	var q queueDTO
	if json.Unmarshal(body, &q) != nil || q.BuildResultKey == "" {
		q = queueDTO{BuildResultKey: key}
	}
	if caps.Rerun == "" {
		c.learn(ctx, func(cp *Capabilities) { cp.Rerun = "yes" })
	}
	planKey := q.PlanKey
	if planKey == "" {
		planKey = key[:strings.LastIndex(key, "-")]
	}
	return provider.Build{Key: q.BuildResultKey, URL: c.URL(q.BuildResultKey), PlanKey: planKey,
		Number: q.BuildNumber, State: provider.StateQueued, Reason: plainReason(q.TriggerReason)}, nil
}

// stopJobs removes every unfinished job of a build from the queue. It
// reports whether at least one job was stopped.
func (c *Client) stopJobs(ctx context.Context, key string) (bool, error) {
	var r resultDTO
	if err := c.getJSON(ctx, api+"/result/"+url.PathEscape(key), url.Values{"expand": {buildExpand}}, &r); err != nil {
		if errors.Is(err, errs.ErrNotFound) {
			return false, nil // let the caller report the original 404
		}
		return false, c.notFoundAs(err, "build", key, "")
	}
	stopped := false
	for _, stage := range r.Stages.Stage {
		for _, job := range stage.Results.Result {
			switch jobState(job) {
			case provider.StateQueued, provider.StateRunning:
			default:
				continue
			}
			if err := c.dequeue(ctx, resultKey(job)); err != nil {
				if statusOf(err) == http.StatusNotFound {
					continue // the job finished in the meantime
				}
				return stopped, c.notFoundAs(err, "job", resultKey(job), "")
			}
			stopped = true
		}
	}
	return stopped, nil
}

// FetchLog returns log lines of a job result from o.Offset on.
func (c *Client) FetchLog(ctx context.Context, jobKey string, o provider.LogOptions) (provider.LogChunk, error) {
	caps := c.fresh(ctx)
	if caps.Log != "download" {
		chunk, err := c.logFrom(ctx, caps, jobKey, o.Offset)
		if err == nil {
			if caps.Log == "" {
				c.learn(ctx, func(cp *Capabilities) { cp.Log = "entries" })
			}
			return chunk, nil
		}
		if !isUnsupportedStatus(err) && !errors.Is(err, errs.ErrUnsupported) {
			return provider.LogChunk{}, err
		}
	}
	chunk, err := c.logDownload(ctx, jobKey, o.Offset)
	if err != nil {
		return provider.LogChunk{}, c.notFoundAs(err, "job", jobKey, "")
	}
	if caps.Log == "" {
		c.learn(ctx, func(cp *Capabilities) { cp.Log = "download" })
	}
	return chunk, nil
}

// logFrom reads a job's log entries from offset on. From an offset, it
// reads the log's last entries, as many as it gained since, on a server
// that returns a log's last entries; otherwise it reads the whole log.
func (c *Client) logFrom(ctx context.Context, caps Capabilities, jobKey string, offset int) (provider.LogChunk, error) {
	if offset > 0 && caps.LogEnd != "first" {
		chunk, ok, err := c.logTail(ctx, caps, jobKey, offset)
		if err != nil || ok {
			return chunk, err
		}
	}
	return c.logEntries(ctx, jobKey, offset)
}

// logTail reads a log's lines from offset on through its last entries,
// logStep first and more while what it read starts after offset, so
// following a log reads what it gained rather than all of it. It returns
// the same lines and Next as logEntries. It reports false, having returned
// nothing, when the server's pages may not be a log's last entries.
func (c *Client) logTail(ctx context.Context, caps Capabilities, jobKey string, offset int) (provider.LogChunk, bool, error) {
	n := min(logStep, logMax)
	for {
		page, err := c.readLogEntries(ctx, jobKey, n)
		if err != nil {
			return provider.LogChunk{}, false, err
		}
		got, size := len(page.lines), page.size
		if size <= got { // the whole log
			return page.from(min(offset, got), got), true, nil
		}
		if got == 0 {
			return provider.LogChunk{}, false, nil
		}
		if caps.LogEnd == "" {
			end, err := c.logEnd(ctx, jobKey, page)
			if err != nil || end == "" {
				return provider.LogChunk{}, false, err
			}
			c.learn(ctx, func(cp *Capabilities) { cp.LogEnd = end })
			if caps.LogEnd = end; end != "last" {
				return provider.LogChunk{}, false, nil
			}
		}
		base := size - got
		if base <= offset || n >= logMax {
			return page.from(min(max(offset, base), size)-base, size), true, nil
		}
		n = min(logMax, max(2*n, size-offset+logStep))
	}
}

// logEnd tells which end of a log page holds, by asking for a few entries
// only: "last" when they end page, "first" when they start it, "" when a
// log that grew in between or repeated lines leave it unclear.
func (c *Client) logEnd(ctx context.Context, jobKey string, page logPage) (string, error) {
	const k = 3
	if len(page.lines) <= k {
		return "", nil
	}
	probe, err := c.readLogEntries(ctx, jobKey, k)
	if err != nil || probe.size != page.size || len(probe.lines) != k {
		return "", err
	}
	last, first := slices.Equal(probe.lines, page.lines[len(page.lines)-k:]), slices.Equal(probe.lines, page.lines[:k])
	switch {
	case last && !first:
		return "last", nil
	case first && !last:
		return "first", nil
	}
	return "", nil
}

// logEntries reads a job's whole log, up to its last logMax entries, and
// returns its lines from offset on.
func (c *Client) logEntries(ctx context.Context, jobKey string, offset int) (provider.LogChunk, error) {
	page, err := c.readLogEntries(ctx, jobKey, logMax)
	if err != nil {
		return provider.LogChunk{}, err
	}
	got, size := len(page.lines), page.size
	// base is the line number of the first entry read. A log longer than one
	// read comes back as one end of it; one entry more tells which end, so
	// offsets stay right and a follow neither repeats nor stalls. The lines
	// before a last-N page cannot be read from the entries. The download is
	// not used here: it counts agent lines the entries leave out, so an
	// offset from one is wrong in the other.
	base := 0
	if size > got && got > 0 {
		last, err := c.readLogEntries(ctx, jobKey, 1)
		if err != nil {
			return provider.LogChunk{}, err
		}
		if len(last.lines) == 1 && last.lines[0] == page.lines[got-1] {
			base = size - got
		}
	}
	return page.from(min(max(offset, base), base+got)-base, base+got), nil
}

// logPage is the lines one read of a job's log returned.
type logPage struct {
	lines  []string
	stderr []bool // beside lines: the job wrote the line to its error output
	size   int    // how many lines the whole log holds
}

func (p *logPage) add(line string, stderr bool) {
	p.lines = append(p.lines, line)
	p.stderr = append(p.stderr, stderr)
}

// from is the page from its line i on, and next the offset to read after it.
func (p logPage) from(i, next int) provider.LogChunk {
	return provider.LogChunk{Lines: p.lines[i:], Stderr: p.stderr[i:], Next: next}
}

// Bamboo marks a line of a job's error output with this style in the log
// entries, and with this type at the start of the line in the download.
const (
	stderrStyle = "errorOutputLog"
	stderrType  = "error"
)

// readLogEntries reads up to n log entries of a job result, and how many
// the log holds.
func (c *Client) readLogEntries(ctx context.Context, jobKey string, n int) (logPage, error) {
	var r struct {
		LogEntries *envelope `json:"logEntries"`
	}
	q := url.Values{"expand": {"logEntries"}, "max-result": {strconv.Itoa(n)}}
	if err := c.getJSON(ctx, api+"/result/"+url.PathEscape(jobKey), q, &r); err != nil {
		return logPage{}, err
	}
	if r.LogEntries == nil {
		return logPage{}, errs.ErrUnsupported
	}
	var entries []struct {
		Log      string `json:"log"`
		Unstyled string `json:"unstyledLog"`
		Style    string `json:"cssStyle"`
	}
	if len(r.LogEntries.Items) > 0 {
		if err := json.Unmarshal(r.LogEntries.Items, &entries); err != nil {
			return logPage{}, err
		}
	}
	page := logPage{lines: make([]string, 0, len(entries)), stderr: make([]bool, 0, len(entries)), size: r.LogEntries.Size}
	for _, e := range entries {
		line := e.Unstyled
		if line == "" {
			line = html.UnescapeString(e.Log)
		}
		page.add(line, e.Style == stderrStyle)
	}
	return page, nil
}

// logDownload reads the raw log artifact. Its lines look like
// "type<TAB>date<TAB>message"; the message is kept, and whether the type is
// error output.
func (c *Client) logDownload(ctx context.Context, jobResultKey string, offset int) (provider.LogChunk, error) {
	i := strings.LastIndex(jobResultKey, "-")
	if i <= 0 {
		return provider.LogChunk{}, errs.Usagef("%q is not a job result key", jobResultKey)
	}
	jobKey := jobResultKey[:i]
	body, err := c.do(ctx, request{method: http.MethodGet, path: "/download/" + jobKey + "/build_logs/" + jobResultKey + ".log", raw: true})
	if err != nil {
		return provider.LogChunk{}, err
	}
	all := strings.Split(strings.TrimRight(string(body), "\r\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		all = nil
	}
	page := logPage{lines: make([]string, 0, len(all)), stderr: make([]bool, 0, len(all))}
	for _, l := range all {
		l = strings.TrimRight(l, "\r")
		stderr := false
		if parts := strings.SplitN(l, "\t", 3); len(parts) == 3 {
			l, stderr = parts[2], parts[0] == stderrType
		}
		page.add(l, stderr)
	}
	// Keep at most the last logMax lines, as the entries do, so a huge log
	// reads the same whichever path a server offers.
	return page.from(min(max(offset, len(all)-logMax), len(all)), len(all)), nil
}

// agentLineRe matches the line Bamboo writes at the start of a job's log
// when an agent takes the job.
var agentLineRe = regexp.MustCompile(`(?:started building|is being prepared for building|building) on agent (\S.*?)(?:, bamboo version:.*)?\s*$`)

// agentLineLimit is how many lines from the start of a log bam looks through
// for the agent line, which Bamboo writes first.
const agentLineLimit = 40

// agentLogHead is how many bytes of a job's log bam reads to find its agent.
const agentLogHead = 64 << 10

// JobAgent says which agent ran the job whose result key is jobResultKey, as
// the first lines of its downloaded log say. It answers "" when they name no
// agent, such as for a job that has not left the queue.
func (c *Client) JobAgent(ctx context.Context, jobResultKey string) (string, error) {
	i := strings.LastIndex(jobResultKey, "-")
	if i <= 0 {
		return "", errs.Usagef("%q is not a job result key", jobResultKey)
	}
	body, err := c.do(ctx, request{method: http.MethodGet, path: "/download/" + jobResultKey[:i] + "/build_logs/" + jobResultKey + ".log", raw: true, maxBody: agentLogHead})
	if err != nil {
		if statusOf(err) == http.StatusNotFound { // queued, or the log was cleaned up
			return "", nil
		}
		return "", err
	}
	return agentFromLog(string(body)), nil
}

// agentFromLog finds the agent name in the first lines of a raw log, whose
// lines look like "type<TAB>date<TAB>message".
func agentFromLog(raw string) string {
	for n, l := range strings.SplitN(raw, "\n", agentLineLimit+1) {
		if n == agentLineLimit {
			break
		}
		l = strings.TrimRight(l, "\r")
		if parts := strings.SplitN(l, "\t", 3); len(parts) == 3 {
			l = parts[2]
		}
		if m := agentLineRe.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}

// recentReaders is how many plans' builds RecentBuilds reads at once.
const recentReaders = 8

// RecentBuilds lists the server's newest builds, newest first. Bamboo's
// server-wide result list holds only each plan's newest build, so bam takes
// the limit plans whose newest build started last and merges their own
// builds: no other plan has a build that started later than theirs. A plan
// whose builds cannot be read is left out; it fails only when none can be.
func (c *Client) RecentBuilds(ctx context.Context, limit int) ([]provider.Build, error) {
	q := url.Values{"expand": {"results.result"}, "includeAllStates": {"true"}}
	heads, err := pageAll[resultDTO](ctx, c, api+"/result", q, "results", 0)
	if err != nil {
		return nil, err
	}
	latest := make([]provider.Build, 0, len(heads))
	for _, r := range heads {
		latest = append(latest, c.mapBuild(r))
	}
	slices.SortStableFunc(latest, newestFirst)
	var plans []string
	for _, b := range latest {
		if len(plans) == limit {
			break
		}
		if b.PlanKey != "" && !slices.Contains(plans, b.PlanKey) {
			plans = append(plans, b.PlanKey)
		}
	}
	var (
		out    []provider.Build
		first  error
		failed int
		mu     sync.Mutex
		wg     sync.WaitGroup
		sem    = make(chan struct{}, recentReaders)
	)
	for _, p := range plans {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			got, err := c.ListBuilds(ctx, p, provider.ListOptions{Limit: limit, Unfinished: true})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed++
				if first == nil {
					first = err
				}
				return
			}
			out = append(out, got...)
		})
	}
	wg.Wait()
	if len(plans) > 0 && failed == len(plans) {
		return nil, first
	}
	slices.SortStableFunc(out, newestFirst)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// newestFirst orders builds by when they started, or else joined the queue or
// finished, the latest first; a build with no time goes last.
func newestFirst(a, b provider.Build) int {
	return buildTime(b).Compare(buildTime(a))
}

func buildTime(b provider.Build) time.Time {
	for _, t := range []time.Time{b.StartedAt, b.QueuedAt, b.FinishedAt} {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}
