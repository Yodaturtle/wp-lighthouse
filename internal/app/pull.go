package app

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Pull mode: a site that Lighthouse cannot reach asks for work itself. Every command is
// signed only when the site fetches it, so it is as fresh as a pushed one. The site
// answers with the same signed response it would send in push mode.

const (
	// PollInterval is how often a site in pull mode asks for work.
	PollInterval = 60 * time.Second
	// PollOverdue marks a site in pull mode as down when it has not asked for work for this long.
	PollOverdue = 10 * time.Minute
	// pullQueueLifetime is how long a job item waits for a site in pull mode.
	pullQueueLifetime = 24 * time.Hour
	// pullAnswerLifetime is how long Lighthouse waits for the answer to a fetched job item.
	pullAnswerLifetime = 30 * time.Minute
)

type pullResult struct {
	data json.RawMessage
	err  error
}

// pullCmd is a command outside of a job that waits for a site in pull mode.
type pullCmd struct {
	cmd     string
	args    map[string]any
	actor   string
	body    []byte // set when signed; prepared in advance for statements of the recovery key
	sig     string
	nonce   string
	expires time.Time
	done    chan pullResult
	handler func(json.RawMessage, error)
}

type pullQueue struct {
	mu      sync.Mutex
	waiting map[string][]*pullCmd // by site, not fetched yet
	sent    map[string]*pullCmd   // by site and nonce, fetched and not answered yet
	// attended holds until when somebody works on a site in this instance; while so, a poll
	// may wait for work instead of returning empty (session poll).
	attended map[string]time.Time
	// wake ends waiting polls when work came in; held counts them.
	wake *wakeup
	held atomic.Int32
}

func newPullQueue() *pullQueue {
	return &pullQueue{waiting: map[string][]*pullCmd{}, sent: map[string]*pullCmd{}, attended: map[string]time.Time{}, wake: newWakeup()}
}

func (q *pullQueue) add(siteID string, pc *pullCmd) {
	q.mu.Lock()
	q.waiting[siteID] = append(q.waiting[siteID], pc)
	q.mu.Unlock()
	q.wake.broadcast()
}

// Session poll: how long a site counts as attended after the last request about it, how long
// one poll may wait at most, and how many polls may wait at the same time.
const (
	SessionAttend = 5 * time.Minute
	SessionWait   = 25 * time.Second
	maxHeldPolls  = 64
)

// attend notes that somebody works on a site now.
func (q *pullQueue) attend(siteID string, until time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if until.After(q.attended[siteID]) {
		q.attended[siteID] = until
	}
}

// session returns how long a site stays attended from now, 0 when nobody works on it.
func (q *pullQueue) session(siteID string, now time.Time) time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	until, ok := q.attended[siteID]
	if !ok {
		return 0
	}
	if !until.After(now) {
		delete(q.attended, siteID)
		return 0
	}
	return until.Sub(now)
}

// AttendSite notes that somebody works on a site in pull mode, so its connector keeps asking
// for work during the next minutes and takes it at once.
func (a *App) AttendSite(site store.Site) {
	if site.Mode == "pull" && site.RemoteID == 0 && site.Status == "paired" {
		a.pull.attend(site.ID, time.Now().Add(SessionAttend))
	}
}

// cancel removes a command that was not fetched yet. It reports false once the site has it.
func (q *pullQueue) cancel(siteID string, pc *pullCmd) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.waiting[siteID]
	for i, c := range list {
		if c == pc {
			q.waiting[siteID] = append(list[:i:i], list[i+1:]...)
			return true
		}
	}
	return false
}

// pending reports whether a command of the given name waits for the site.
func (q *pullQueue) pending(siteID, cmd string) *pullCmd {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, c := range q.waiting[siteID] {
		if c.cmd == cmd {
			return c
		}
	}
	return nil
}

// next takes the oldest command that is still valid.
func (q *pullQueue) next(siteID string, now time.Time) *pullCmd {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.waiting[siteID]
	for len(list) > 0 {
		c := list[0]
		list = list[1:]
		if now.Before(c.expires) {
			q.waiting[siteID] = list
			return c
		}
		c.finish(nil, &CommandError{"NOT_FETCHED", "@command.not_fetched_in_time"})
	}
	delete(q.waiting, siteID)
	return nil
}

func (q *pullQueue) markSent(siteID string, pc *pullCmd) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sent[siteID+"/"+pc.nonce] = pc
}

func (q *pullQueue) takeSent(siteID, nonce string) *pullCmd {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := siteID + "/" + nonce
	pc := q.sent[key]
	delete(q.sent, key)
	return pc
}

// sweep drops answers that never came and commands nobody fetched.
func (q *pullQueue) sweep(now time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for key, pc := range q.sent {
		if now.After(pc.expires.Add(pullAnswerLifetime)) {
			delete(q.sent, key)
		}
	}
	for site, list := range q.waiting {
		keep := list[:0]
		for _, c := range list {
			if now.Before(c.expires) {
				keep = append(keep, c)
			} else {
				c.finish(nil, &CommandError{"NOT_FETCHED", "@command.not_fetched_in_time"})
			}
		}
		if len(keep) == 0 {
			delete(q.waiting, site)
		} else {
			q.waiting[site] = keep
		}
	}
}

func (pc *pullCmd) finish(data json.RawMessage, err error) {
	if pc.handler != nil {
		pc.handler(data, err)
	}
	select {
	case pc.done <- pullResult{data, err}:
	default:
	}
}

// sendPull queues a command for a site in pull mode and waits a limited time for the answer.
// A command the site has not fetched within that time is withdrawn, so nothing happens later
// behind the back of the person who triggered it.
func (a *App) sendPull(ctx context.Context, site store.Site, cmd string, args map[string]any, actor string, timeout time.Duration) (json.RawMessage, error) {
	wait := min(timeout, a.PullWait)
	pc := &pullCmd{cmd: cmd, args: args, actor: actor, expires: time.Now().Add(wait), done: make(chan pullResult, 1)}
	// Somebody waits for the answer: a connector in a session takes the command at once.
	a.AttendSite(site)
	a.pull.add(site.ID, pc)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case r := <-pc.done:
		return r.data, r.err
	case <-timer.C:
	case <-ctx.Done():
	}
	if a.pull.cancel(site.ID, pc) {
		return nil, &CommandError{"NOT_FETCHED", "@command.not_fetched"}
	}
	select {
	case r := <-pc.done:
		return r.data, r.err
	default:
	}
	return nil, &CommandError{"PENDING", "@command.fetched_pending"}
}

// pollQueued are the commands besides the changing commands of the standard management that
// change a site. For a site in pull mode they are not waited for: they go into a job of their
// own, the site fetches them with its next poll, and the job shows the result.
var pollQueued = map[string]bool{
	"settings.set": true, "settings.action": true, "caps.set": true, "protect.set": true,
	"instances.caps": true, RecoveryCommand: true,
}

// queuesForPoll reports whether a command for a site in pull mode waits in a job.
func queuesForPoll(cmd string) bool {
	if pollQueued[cmd] {
		return true
	}
	spec, ok := ManageCommands[cmd]
	return ok && spec.Change
}

// QueuedChange is the answer to a change that waits for the next poll of the site.
type QueuedChange struct {
	Queued  bool   `json:"queued"`
	Job     int64  `json:"job"`
	Message string `json:"message"`
}

// queueForPoll puts a change for a site in pull mode into a job with a closing inventory and
// answers right away. Saving in Lighthouse does not wait for the site.
func (a *App) queueForPoll(site store.Site, cmd string, args map[string]any, actor string) (json.RawMessage, error) {
	copied := make(map[string]any, len(args))
	for k, v := range args {
		copied[k] = v
	}
	items := []store.JobItem{
		{SiteID: site.ID, SiteName: site.Name, Command: cmd, Label: lang.Ref("jobs.label_change", lang.Params{"command": cmd}), Args: itemArgs(actor, copied)},
		{SiteID: site.ID, SiteName: site.Name, Command: store.FinalReport, Label: lang.Ref("jobs.label_inventory", nil), Args: itemArgs(actor, map[string]any{})},
	}
	id, err := a.Store.CreateJob(cmd, lang.Ref("jobs.title_change", lang.Params{"name": site.Name}), actor, items)
	if err != nil {
		return nil, err
	}
	a.AttendSite(site)
	a.Wake()
	return json.Marshal(QueuedChange{Queued: true, Job: id, Message: lang.Ref("command.queued_for_poll", lang.Params{"job": id})})
}

// queueReport asks a site in pull mode for its inventory with its next poll. An inventory
// request that is already waiting is reused. The returned channel delivers the result.
func (a *App) queueReport(site store.Site, actor string, scan ...bool) chan pullResult {
	withScan := len(scan) > 0 && scan[0]
	if pc := a.pull.pending(site.ID, "report"); pc != nil {
		if withScan {
			pc.args["scan"] = true
		}
		ch := make(chan pullResult, 1)
		prev := pc.handler
		pc.handler = func(data json.RawMessage, err error) {
			if prev != nil {
				prev(data, err)
			}
			ch <- pullResult{data, err}
		}
		return ch
	}
	done := make(chan pullResult, 1)
	args := map[string]any{}
	if withScan {
		args["scan"] = true
	}
	pc := &pullCmd{cmd: "report", args: args, actor: actor, expires: time.Now().Add(time.Hour), done: make(chan pullResult, 1)}
	pc.handler = func(data json.RawMessage, err error) {
		if err == nil {
			if fresh, ferr := a.Store.Site(site.ID); ferr == nil {
				err = a.ProcessReport(fresh, data)
			}
		}
		if err != nil {
			a.Store.SetSiteError(site.ID, siteErrorText(err))
		}
		done <- pullResult{data, err}
	}
	a.pull.add(site.ID, pc)
	return done
}

// refreshPull requests the inventory of a site in pull mode and waits a limited time.
func (a *App) refreshPull(ctx context.Context, site store.Site, actor string, scan bool) error {
	done := a.queueReport(site, actor, scan)
	timer := time.NewTimer(a.PullWait)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.err
	case <-timer.C:
	case <-ctx.Done():
	}
	return &CommandError{"QUEUED", "@command.queued_pull"}
}

// PollAnswer is what a site in pull mode receives for a poll or a result: the current mode
// and, if there is work, one signed command.
type PollAnswer struct {
	OK       bool         `json:"ok"`
	Site     string       `json:"site"`
	Time     int64        `json:"time"`
	Mode     string       `json:"mode"`
	Interval int          `json:"interval"`
	Catalog  string       `json:"catalog"`
	Command  *PollCommand `json:"command"`
	// Recovery: hash and fingerprint of the recovery key when the site last reported another one.
	Recovery map[string]any `json:"recovery,omitempty"`
	// Session: for how many more seconds somebody works on the site; the connector keeps
	// asking for work meanwhile (connector 0.35 and later).
	Session int `json:"session,omitempty"`
}

// PollCommand carries the exact bytes of a signed command and the signature.
type PollCommand struct {
	Body      string `json:"body"`
	Signature string `json:"signature"`
}

// HandlePoll records a poll and hands out the next command for the site. A connector that
// offers to wait (wait > 0) gets an answer only when there is work or the time is up, as long
// as somebody works on the site in this instance; the answer says how long that lasts.
func (a *App) HandlePoll(ctx context.Context, site store.Site, report json.RawMessage, mode string, wait time.Duration) PollAnswer {
	a.Store.TouchPoll(site.ID)
	if mode == "push" || mode == "pull" {
		a.Store.SetSiteMode(site.ID, mode)
	}
	if len(report) > 0 && site.Status == "paired" {
		if err := a.ProcessReport(site, report); err != nil {
			a.Store.SetSiteError(site.ID, siteErrorText(err))
		}
	}
	// Taken before looking for work, so work that comes in meanwhile is not missed.
	woken := a.pull.wake.wait()
	ans := a.pollAnswer(site)
	wait = min(wait, SessionWait)
	if ans.Command == nil && wait > 0 && site.Mode == "pull" && a.pull.session(site.ID, time.Now()) > 0 {
		if a.pull.held.Add(1) <= maxHeldPolls {
			timer := time.NewTimer(wait)
			select {
			case <-woken:
			case <-timer.C:
			case <-ctx.Done():
			case <-a.stop:
			}
			timer.Stop()
			ans = a.pollAnswer(site)
		}
		a.pull.held.Add(-1)
	}
	ans.Session = int(a.pull.session(site.ID, time.Now()).Seconds())
	return ans
}

func (a *App) pollAnswer(site store.Site) PollAnswer {
	ans := PollAnswer{OK: true, Site: site.ID, Time: time.Now().Unix(), Mode: site.Mode, Interval: int(PollInterval.Seconds()), Catalog: a.CatalogStamp(site)}
	if site.Mode == "pull" && site.Status == "paired" {
		ans.Command = a.nextPullCommand(site)
	}
	// The key reaches a site in pull mode with the next poll, judged by its last report.
	if fresh, err := a.Store.Site(site.ID); err == nil {
		ans.Recovery = a.RecoveryForAnswer(fresh, reportOf(fresh).Recovery)
	}
	return ans
}

// nextPullCommand signs the next waiting command: first commands outside of jobs, then job items.
func (a *App) nextPullCommand(site store.Site) *PollCommand {
	now := time.Now()
	a.pull.sweep(now)
	if pc := a.pull.next(site.ID, now); pc != nil {
		if pc.body == nil {
			if a.Paused() {
				pc.finish(nil, &CommandError{"PAUSED", "@command.paused"})
				return nil
			}
			pc.nonce = keys.RandomToken(16)
			pc.body, pc.sig = a.signCommand(site, pc.cmd, pc.args, pc.actor, pc.nonce, now)
		}
		a.pull.markSent(site.ID, pc)
		return &PollCommand{Body: string(pc.body), Signature: pc.sig}
	}
	if a.Paused() {
		return nil
	}
	// An item whose preparation fails is closed right away, and the next one is tried.
	for range 5 {
		nonce := keys.RandomToken(16)
		item, ok := a.Store.ClaimPullItem(site.ID, nonce)
		if !ok {
			return nil
		}
		args, actor, _, problem := a.prepareItem(item, site)
		if problem != "" {
			a.Store.Audit(actor, "", "job.item_failed", site.Name, lang.Pair(item.Label, problem))
			a.finishItem(item, "failed", problem)
			continue
		}
		if item.Command == store.FinalReport && a.Store.HasQueuedWork(site.ID) {
			a.finishItem(item, "ok", "@jobs.msg_follows")
			continue
		}
		if item.Command == SecurityCheck {
			// A site in pull mode checks its files with the inventory it is asked for here;
			// the look from outside runs alongside.
			if repo.CompareVersions(site.ConnectorVersion, ScanMinConnector) >= 0 {
				args["scan"] = true
			}
			if a.ProbeModeOf(site) != ProbeOff {
				a.workers.Add(1)
				go func(site store.Site) {
					defer a.workers.Done()
					ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
					defer cancel()
					a.runProbe(ctx, site)
				}(site)
			}
		}
		body, sig := a.signCommand(site, wireCommand(site, item.Command), args, actor, nonce, now)
		return &PollCommand{Body: string(body), Signature: sig}
	}
	return nil
}

func (a *App) signCommand(site store.Site, cmd string, args map[string]any, actor, nonce string, now time.Time) ([]byte, string) {
	if args == nil {
		args = map[string]any{}
	}
	command := protocol.Command{
		V: protocol.Version, Instance: a.InstanceID(), Site: site.ID, Cmd: cmd, Args: args, Actor: actor,
		Iat: now.Unix(), Exp: now.Add(protocol.CommandLifetime).Unix(), Nonce: nonce,
	}
	body, _ := json.Marshal(command)
	return body, a.Keys.Sign(body)
}

// HandlePullResult takes the signed answer of a site in pull mode to a fetched command.
// Answers to unknown commands are accepted and ignored, so the site can drop them.
func (a *App) HandlePullResult(site store.Site, raw []byte, sig string) (PollAnswer, error) {
	if !keys.Verify(site.SiteKey, raw, sig) {
		return PollAnswer{}, &CommandError{"BAD_SIGNATURE", "@command.bad_signature"}
	}
	var answer protocol.Response
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Site != site.ID || answer.Nonce == "" {
		return PollAnswer{}, &CommandError{"BAD_RESPONSE", "@command.answer_incomplete"}
	}
	a.Store.TouchPoll(site.ID)
	data, err := answerResult(answer)
	if pc := a.pull.takeSent(site.ID, answer.Nonce); pc != nil {
		pc.finish(data, err)
	} else if item, ierr := a.Store.PullItemByNonce(site.ID, answer.Nonce); ierr == nil {
		_, actor := itemArguments(item)
		status, message := a.completeItem(item, site, actor, data, err)
		if item.Status == statusCancelled {
			// Cancelled meanwhile: what the site did all the same is what counts.
			a.Store.CorrectItem(item.ID, status, message)
		} else {
			a.finishItem(item, status, message)
		}
		a.Wake() // the next item of a site in push mode can go out now
	}
	fresh, ferr := a.Store.Site(site.ID)
	if ferr != nil {
		return PollAnswer{OK: true, Site: site.ID, Time: time.Now().Unix(), Mode: site.Mode}, nil
	}
	return a.pollAnswer(fresh), nil
}

// expirePullItems closes job items that a site in pull mode did not fetch or answer in time.
func (a *App) expirePullItems(now time.Time) {
	items, err := a.Store.StalePullItems(now.Add(-pullQueueLifetime).Unix(), now.Add(-pullAnswerLifetime).Unix())
	if err != nil {
		return
	}
	for _, it := range items {
		msg := "@command.not_fetched_day"
		if it.Status == "running" {
			msg = "@command.no_result"
		}
		_, actor := itemArguments(it)
		a.Store.Audit(actor, "", "job.item_failed", it.SiteName, lang.Pair(it.Label, msg))
		a.finishItem(it, "failed", msg)
	}
}

// checkPolling watches a site in pull mode: it counts as down when it stopped asking for work.
func (a *App) checkPolling(site store.Site, now time.Time) {
	last := site.LastPollAt
	if last == 0 {
		last = site.LastSeenAt
	}
	previous := site.HTTPState
	site.HTTPStatus, site.HTTPMillis, site.HTTPCheckedAt, site.CertExpiresAt = 0, 0, now.Unix(), 0
	if last > 0 && now.Sub(time.Unix(last, 0)) <= PollOverdue {
		site.HTTPError, site.HTTPFails = "", 0
		if previous != "up" {
			downSince := site.HTTPSince
			site.HTTPState, site.HTTPSince = "up", now.Unix()
			if previous == "down" {
				a.Store.Audit(systemActor, "", "site.up", site.Name, "@auditlog.polling_again")
				a.notifySite(EventReach, LevelOK, site, lang.T("mail_texts.reach_up_subject", lang.Params{"site": site.Name}),
					lang.T("mail_texts.polling_up_body", lang.Params{"site": site.Name, "url": site.URL, "duration": humanDuration(now.Sub(time.Unix(downSince, 0)))}))
			}
		}
	} else {
		problem := "@monitor.no_poll_yet"
		if last > 0 {
			problem = lang.Ref("monitor.no_poll_since", lang.Params{"time": lang.DateTime(time.Unix(last, 0))})
		}
		site.HTTPError, site.HTTPFails = problem, site.HTTPFails+1
		if previous != "down" {
			site.HTTPState, site.HTTPSince = "down", now.Unix()
			a.Store.Audit(systemActor, "", "site.down", site.Name, problem)
			a.notifySite(EventReach, LevelError, site, lang.T("mail_texts.reach_down_subject", lang.Params{"site": site.Name}),
				lang.T("mail_texts.polling_down_body", lang.Params{"site": site.Name, "url": site.URL, "problem": problem}))
		}
	}
	a.Store.SaveReachability(site)
}

// LoginTicket is the signed hand-over the browser carries to a site in pull mode. The site
// checks it like a command: signature, site, lifetime and a nonce that works only once.
func (a *App) LoginTicket(site store.Site, actor string, args map[string]any) (string, string) {
	now := time.Now()
	if args == nil {
		args = map[string]any{}
	}
	body, sig := a.signCommand(site, "login", args, actor, keys.RandomToken(16), now)
	return string(body), sig
}

// PullMinConnector is the first connector version that understands pull mode.
const PullMinConnector = "0.5.0"

// ChangeMode prepares the switch of a site between push and pull mode and returns a note for
// the user. Lighthouse cannot tell a site in pull mode anything directly: it learns the new
// mode with its next poll. A site in push mode is told right away.
func (a *App) ChangeMode(ctx context.Context, site store.Site, mode, actor string) (string, error) {
	if site.Status == "pending" || site.SiteKey == "" {
		return "", nil
	}
	if mode == "pull" && repo.CompareVersions(site.ConnectorVersion, PullMinConnector) < 0 {
		return "", InvalidP("errors.pull_connector_too_old", lang.Params{"min": PullMinConnector, "current": site.ConnectorVersion})
	}
	if mode == "push" {
		return "@command.mode_next_poll", nil
	}
	if site.Status != "paired" {
		return "@command.mode_next_report", nil
	}
	if _, err := a.SendCommand(ctx, site, "mode.set", map[string]any{"mode": mode}, actor, 20*time.Second); err != nil {
		return "@command.mode_unreached", nil
	}
	return "@command.mode_pull_now", nil
}
