package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"
)

// Password sign-in is guarded on three levels, all answering a locked key with
// the same refusal whether or not the account exists:
//
//   - the address and email together: 5 failures, then 1, 2, 5, 15 minutes
//     and 1 hour for every further failure. This is the level that stops a
//     guesser at one address.
//   - the email from anywhere: a high threshold and a 15 minute ceiling. It
//     slows an attack spread over many addresses, but it can only ever lock
//     the real parent out briefly, and passkey sign-in is not affected.
//   - the address across emails: stops a spray over many accounts.
//
// Apart from these, attempts that reach the password hash are counted in pools
// by address: an address belongs to one of loginBuckets pools and each pool
// allows loginBucketMax hashes a minute. An attempt that is refused for a lock
// costs no hashing and is not counted, and one noisy address can only spend
// its own pool, never the whole server's.
//
// Counters live in memory and are written through to the database, so a
// restart does not hand an attacker a fresh budget. A counter is forgotten
// after a day without a failure.
const (
	kindPair  = "pair"
	kindEmail = "email"
	kindIP    = "ip"

	backoffDecay = 24 * time.Hour
	backoffCap   = 20000

	// notifyAfterFails failures against one existing account tell the parents,
	// at most once per notifyEvery.
	notifyAfterFails = 5
	notifyEvery      = time.Hour

	// loginBuckets pools of loginBucketMax password hashes a minute each.
	// Argon2 runs at most four at a time. loginBucketMax is above the 30
	// failures that lock one address, so a single noisy address is stopped by
	// its own lock before it can use up a pool shared with other addresses.
	loginBuckets   = 128
	loginBucketMax = 60
)

type backoffPolicy struct {
	threshold int
	tiers     []time.Duration
}

var backoffPolicies = map[string]backoffPolicy{
	kindPair:  {5, []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}},
	kindEmail: {25, []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}},
	kindIP:    {30, []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}},
}

// lock is how long a key stays locked after its fails-th failure.
func (p backoffPolicy) lock(fails int) time.Duration {
	if fails < p.threshold {
		return 0
	}
	i := fails - p.threshold
	if i >= len(p.tiers) {
		i = len(p.tiers) - 1
	}
	return p.tiers[i]
}

type backoffState struct {
	kind                  string
	fails                 int
	last, until, notified int64 // unix milliseconds
}

func (s *backoffState) row(key string) backoffRow {
	return backoffRow{Key: key, Kind: s.kind, Fails: s.fails, LastFail: s.last, LockedUntil: s.until, NotifiedAt: s.notified}
}

type guardKey struct{ kind, key string }

// loginGuard holds the failure counters of password sign-in.
type loginGuard struct {
	store *Store
	log   *slog.Logger

	mu sync.Mutex
	m  map[string]*backoffState

	pools [loginBuckets]attemptPool
}

// attemptPool counts the password hashes of one address bucket in the current minute.
type attemptPool struct {
	mu     sync.Mutex
	window int64
	count  int
}

// newLoginGuard loads the counters that are still relevant at now.
func newLoginGuard(ctx context.Context, store *Store, log *slog.Logger, now time.Time) (*loginGuard, error) {
	g := &loginGuard{store: store, log: log, m: map[string]*backoffState{}}
	rows, err := store.LoadBackoff(ctx, ms(now.Add(-backoffDecay)))
	if err != nil {
		return nil, err
	}
	for _, b := range rows {
		if _, ok := backoffPolicies[b.Kind]; !ok {
			continue
		}
		g.m[b.Key] = &backoffState{kind: b.Kind, fails: b.Fails, last: b.LastFail, until: b.LockedUntil, notified: b.NotifiedAt}
	}
	return g, nil
}

func backoffKey(kind, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func guardKeys(ip, email string) [3]guardKey {
	return [3]guardKey{
		{kindPair, backoffKey(kindPair, ip+"\x00"+email)},
		{kindEmail, backoffKey(kindEmail, email)},
		{kindIP, backoffKey(kindIP, ip)},
	}
}

// reserve counts one password attempt that is about to reach the hash against
// the pool of ip's bucket. It reports false when that pool is spent this minute.
func (g *loginGuard) reserve(ip string, now time.Time) bool {
	sum := sha256.Sum256([]byte("bucket\x00" + ip))
	p := &g.pools[int(sum[0])%loginBuckets]
	window := now.Unix() / 60
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.window != window {
		p.window, p.count = window, 0
	}
	if p.count >= loginBucketMax {
		return false
	}
	p.count++
	return true
}

// wait is the longest remaining lock over the keys of this attempt, 0 when none.
func (g *loginGuard) wait(ip, email string, now time.Time) time.Duration {
	nowMs := ms(now)
	var longest int64
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range guardKeys(ip, email) {
		if st := g.m[k.key]; st != nil && st.until-nowMs > longest {
			longest = st.until - nowMs
		}
	}
	return time.Duration(longest) * time.Millisecond
}

// failed records one failed password attempt on all three keys. known says the
// email belongs to a parent; notify is true when the parents should be told
// about repeated failures, which happens at most once per notifyEvery.
func (g *loginGuard) failed(ctx context.Context, ip, email string, now time.Time, known bool) (notify bool) {
	nowMs := ms(now)
	g.mu.Lock()
	defer g.mu.Unlock()
	rows := make([]backoffRow, 0, 3)
	for _, k := range guardKeys(ip, email) {
		st := g.m[k.key]
		if st == nil {
			g.makeRoomLocked(ctx, nowMs)
			st = &backoffState{kind: k.kind}
			g.m[k.key] = st
		}
		if nowMs-st.last > backoffDecay.Milliseconds() && st.until <= nowMs {
			st.fails = 0
		}
		st.fails++
		st.last = nowMs
		if d := backoffPolicies[k.kind].lock(st.fails); d > 0 {
			st.until = nowMs + d.Milliseconds()
		}
		if k.kind == kindEmail && known && st.fails >= notifyAfterFails && nowMs-st.notified >= notifyEvery.Milliseconds() {
			st.notified = nowMs
			notify = true
		}
		rows = append(rows, st.row(k.key))
	}
	if err := g.store.SaveBackoff(ctx, rows...); err != nil {
		g.log.Warn("save sign-in counters", "err", err)
	}
	return notify
}

// succeeded forgets the counters of a signed-in address and email.
func (g *loginGuard) succeeded(ctx context.Context, ip, email string, now time.Time) {
	keys := guardKeys(ip, email)
	g.clear(ctx, now, keys[0], keys[1])
}

// clearEmail forgets the email-wide counter. A parent who just proved who they
// are with a passkey must not stay slowed down by guesses from elsewhere.
func (g *loginGuard) clearEmail(ctx context.Context, email string, now time.Time) {
	g.clear(ctx, now, guardKey{kindEmail, backoffKey(kindEmail, email)})
}

// clear resets keys. A counter that sent a notification is kept, empty, until
// the notification window passes so the next burst cannot notify again at once.
func (g *loginGuard) clear(ctx context.Context, now time.Time, keys ...guardKey) {
	nowMs := ms(now)
	g.mu.Lock()
	defer g.mu.Unlock()
	var drop []string
	var save []backoffRow
	for _, k := range keys {
		st := g.m[k.key]
		if st == nil {
			continue
		}
		if nowMs-st.notified < notifyEvery.Milliseconds() {
			st.fails, st.until = 0, 0
			save = append(save, st.row(k.key))
			continue
		}
		delete(g.m, k.key)
		drop = append(drop, k.key)
	}
	if len(save) > 0 {
		if err := g.store.SaveBackoff(ctx, save...); err != nil {
			g.log.Warn("save sign-in counters", "err", err)
		}
	}
	if len(drop) > 0 {
		if err := g.store.DeleteBackoff(ctx, drop...); err != nil {
			g.log.Warn("delete sign-in counters", "err", err)
		}
	}
}

// makeRoomLocked keeps the table bounded when many different keys fail.
func (g *loginGuard) makeRoomLocked(ctx context.Context, nowMs int64) {
	if len(g.m) < backoffCap {
		return
	}
	g.sweepLocked(nowMs)
	var drop []string
	for k, st := range g.m {
		if len(g.m)-len(drop) < backoffCap {
			break
		}
		if st.until <= nowMs {
			drop = append(drop, k)
		}
	}
	for _, k := range drop {
		delete(g.m, k)
	}
	if len(drop) > 0 {
		if err := g.store.DeleteBackoff(ctx, drop...); err != nil {
			g.log.Warn("delete sign-in counters", "err", err)
		}
	}
}

func (g *loginGuard) sweepLocked(nowMs int64) {
	for k, st := range g.m {
		if st.until <= nowMs && nowMs-st.last > backoffDecay.Milliseconds() {
			delete(g.m, k)
		}
	}
}

// sweep forgets counters that have been quiet for a day, in memory and on disk.
func (g *loginGuard) sweep(ctx context.Context, now time.Time) {
	g.mu.Lock()
	g.sweepLocked(ms(now))
	g.mu.Unlock()
	if err := g.store.PurgeBackoff(ctx, ms(now.Add(-backoffDecay))); err != nil {
		g.log.Warn("purge sign-in counters", "err", err)
	}
}
