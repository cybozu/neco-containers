package route

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
)

const (
	// dumpInterval is the minimum interval of the dumps triggered by notifications.
	// It bounds the cost of the dumps while routes keep changing, e.g. when BIRD reconverges.
	// A notification after a quiet period triggers a dump immediately.
	dumpInterval = time.Second

	// resyncInterval is the maximum interval of the dumps.
	// Linux does not notify some removals, e.g. routes removed when their device goes down.
	resyncInterval = 30 * time.Second

	// restartDelay is the delay before subscribing again after the subscription stops.
	restartDelay = time.Second
)

// changeLabels are the labels of changes_total except node.
type changeLabels struct {
	protocol  string
	op        string
	isDefault bool
}

// routeSnapshot is the state of the informer at a time.
type routeSnapshot struct {
	// dumpedAt is the start time of the last successful dump, or zero before the first dump.
	dumpedAt time.Time
	// usableNexthopsOfDefaultRoutes maps the priorities of the default routes to the numbers of their usable next hops.
	defaultNexthops map[int]int
	// changes counts the notifications.
	changes map[changeLabels]float64
}

// routeInformer keeps the cache of the IPv4 main table up to date and counts the route notifications.
// It dumps the table into the cache when notifications arrive.
// It also logs the notifications of default routes, and when the node loses all of its default routes and when one comes back.
type routeInformer struct {
	logger *slog.Logger
	cache  routeCache

	// firstDumpDone is closed when the first dump succeeds.
	firstDumpDone      chan struct{}
	closeFirstDumpDone sync.Once

	mu      sync.Mutex
	changes map[changeLabels]float64
}

func newRouteInformer(logger *slog.Logger) *routeInformer {
	return &routeInformer{
		logger:        logger,
		firstDumpDone: make(chan struct{}),
		changes:       make(map[changeLabels]float64),
	}
}

// startWatchingRoutes starts watching the table in the background until ctx is cancelled.
// The cache is filled by the first dump after subscribing. See waitForFirstDump.
func (i *routeInformer) startWatchingRoutes(ctx context.Context) {
	go i.keepSubscribingRouteUpdates(ctx)
}

// waitForFirstDump returns a channel closed when the first dump succeeds.
func (i *routeInformer) waitForFirstDump() <-chan struct{} {
	return i.firstDumpDone
}

// snapshot returns the current state.
func (i *routeInformer) snapshot() routeSnapshot {
	s := routeSnapshot{
		dumpedAt:        i.cache.lastDumpedAt(),
		defaultNexthops: i.cache.usableNexthopsOfDefaultRoutes(),
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	s.changes = maps.Clone(i.changes)
	return s
}

// keepSubscribingRouteUpdates keeps the subscription until ctx is cancelled.
func (i *routeInformer) keepSubscribingRouteUpdates(ctx context.Context) {
	for {
		err := i.watchRouteUpdates(ctx)
		if ctx.Err() != nil {
			return
		}
		// Notifications are lost until the dump after subscribing again.
		i.logger.WarnContext(ctx, "route subscription stopped; subscribing again", slog.Any("error", err))

		select {
		case <-ctx.Done():
			return
		case <-time.After(restartDelay):
		}
	}
}

// watchRouteUpdates subscribes to route notifications and dumps the table when they arrive, until the subscription stops.
// It returns the error that stopped it.
func (i *routeInformer) watchRouteUpdates(ctx context.Context) error {
	sub, err := subscribeRouteUpdates()
	if err != nil {
		return err
	}
	defer sub.unsubscribe()

	// Subscribe first, then dump, so that no change is missed between them.
	// The changes during the subscription loss were not notified, so the dump does not report when they happened.
	var sched dumpSchedule
	sched.recordDump(i.dumpRoutesIntoCache(ctx, sched.notifiedAt), time.Now())
	timer := time.NewTimer(time.Until(sched.nextDumpAt()))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case u, ok := <-sub.updates:
			if !ok {
				return sub.errorThatStopped()
			}
			i.handleRouteUpdate(ctx, &u, &sched)
		case <-timer.C:
			// The notifications already received are reflected in the dump.
			for range len(sub.updates) {
				u, ok := <-sub.updates
				if !ok {
					break
				}
				i.handleRouteUpdate(ctx, &u, &sched)
			}
			sched.recordDump(i.dumpRoutesIntoCache(ctx, sched.notifiedAt), time.Now())
		}
		timer.Reset(time.Until(sched.nextDumpAt()))
	}
}

// handleRouteUpdate counts a route notification, logs it if it is about a default route, and schedules a dump.
func (i *routeInformer) handleRouteUpdate(ctx context.Context, u *netlink.RouteUpdate, sched *dumpSchedule) {
	n, ok := parseNetlinkRouteUpdate(u)
	if !ok {
		return
	}
	i.countNotification(&n)
	if n.route.isDefault() {
		i.logDefaultRouteNotification(ctx, &n)
	}
	sched.recordNotification(n.route.isDefault(), time.Now())
}

// countNotification counts a notification in changes_total.
func (i *routeInformer) countNotification(n *notification) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.changes[changeLabels{protocol: n.route.protocol, op: n.op, isDefault: n.route.isDefault()}]++
}

// dumpRoutesIntoCache replaces the cache with a dump and logs when the node loses all of its default routes and when one comes back.
// notifiedAt is the time of the first notification of a default route since the previous dump, or zero.
// The logs tell when the node had no default route, even if they reach the log storage after the routes come back.
func (i *routeInformer) dumpRoutesIntoCache(ctx context.Context, notifiedAt time.Time) error {
	// Take the time before the dump, so that a change missed by this dump happened after it.
	// It is not_before of the change found by the next dump.
	startedAt := time.Now()
	routes, err := listMainTableRoutes()
	if err != nil {
		// A dump is interrupted when the table changes during it, e.g. while BIRD reconverges.
		// The change triggers another dump.
		if !errors.Is(err, netlink.ErrDumpInterrupted) {
			i.logger.WarnContext(ctx, "failed to list routes", slog.Any("error", err))
		}
		return err
	}

	// Before the first dump, the node is assumed to have a default route,
	// so that the first dump logs the loss if the node has none.
	// The cache is replaced only here, so it does not change between the calls.
	prev := i.cache.lastDumpedAt()
	had := prev.IsZero() || i.cache.hasDefaultRoute()
	i.cache.replaceRoutes(routes, startedAt)
	i.closeFirstDumpDone.Do(func() { close(i.firstDumpDone) })
	has := i.cache.hasDefaultRoute()
	if had == has {
		return nil
	}

	// The change happened after notBefore: the first notification, or the previous dump if the change was not notified.
	// The first dump has no notBefore, as the route may have been missing before the start.
	detectedBy, notBefore := "notification", notifiedAt
	if notifiedAt.IsZero() || prev.IsZero() {
		detectedBy, notBefore = "dump", prev
	}
	attrs := []slog.Attr{slog.String("detected_by", detectedBy)}
	if !notBefore.IsZero() {
		attrs = append(attrs, slog.Time("not_before", notBefore))
	}
	if has {
		i.logger.LogAttrs(ctx, slog.LevelInfo, "default route is restored", attrs...)
	} else {
		i.logger.LogAttrs(ctx, slog.LevelWarn, "default route is missing", attrs...)
	}
	return nil
}

// logDefaultRouteNotification logs a notification of a default route.
// Unlike the logs of dumpRoutesIntoCache, it shows every change, including ones merged by a dump and ones leaving other default routes.
func (i *routeInformer) logDefaultRouteNotification(ctx context.Context, n *notification) {
	nexthops := make([]string, 0, len(n.route.nexthops))
	for _, nh := range n.route.nexthops {
		nexthops = append(nexthops, nh.String())
	}
	i.logger.InfoContext(ctx, "default route changed",
		slog.String("op", n.op),
		slog.Int("metric", n.route.priority),
		slog.String("protocol", n.route.protocol),
		slog.String("type", n.route.typ),
		slog.Any("nexthops", nexthops))
}

// dumpSchedule decides when to dump the table next, from what happened since the last dump.
type dumpSchedule struct {
	lastTry time.Time
	failed  bool
	changed bool
	// notifiedAt is the time of the first notification of a default route since the last dump, or zero.
	notifiedAt time.Time
}

// recordNotification records a notification of a route.
func (s *dumpSchedule) recordNotification(isDefault bool, now time.Time) {
	s.changed = true
	if isDefault && s.notifiedAt.IsZero() {
		s.notifiedAt = now
	}
}

// recordDump records a dump finished at now. If it failed, the notifications are kept for the next dump.
func (s *dumpSchedule) recordDump(err error, now time.Time) {
	s.lastTry = now
	if err != nil {
		s.failed = true
		return
	}
	s.failed, s.changed, s.notifiedAt = false, false, time.Time{}
}

// nextDumpAt returns the time of the next dump.
func (s *dumpSchedule) nextDumpAt() time.Time {
	switch {
	case s.failed, s.changed:
		return s.lastTry.Add(dumpInterval)
	}
	return s.lastTry.Add(resyncInterval)
}
