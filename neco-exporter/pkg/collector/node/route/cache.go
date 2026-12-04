package route

import (
	"net/netip"
	"sync"
	"time"
)

// routeKey identifies an IPv4 route in the main table, the same way the kernel does.
type routeKey struct {
	dst      netip.Prefix
	tos      int
	priority int
}

// routeCache is a copy of the IPv4 main table, replaced by each dump.
//
// It is not updated by notifications.
// They are not versioned, so the ones received during a dump may be older than the dump.
type routeCache struct {
	mu sync.Mutex
	// routes maps the keys to the routes. Routes added with `ip route append` share a key.
	routes   map[routeKey][]route
	dumpedAt time.Time
}

// replaceRoutes replaces the routes with a dump started at startedAt.
func (c *routeCache) replaceRoutes(routes []route, startedAt time.Time) {
	m := make(map[routeKey][]route, len(routes))
	for _, r := range routes {
		k := routeKey{dst: r.dst, tos: r.tos, priority: r.priority}
		m[k] = append(m[k], r)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.routes = m
	c.dumpedAt = startedAt
}

// lastDumpedAt returns the start time of the last dump, or zero before the first dump.
func (c *routeCache) lastDumpedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dumpedAt
}

func (c *routeCache) hasDefaultRoute() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.routes {
		if k.dst.Bits() == 0 {
			return true
		}
	}
	return false
}

// usableNexthopsOfDefaultRoutes returns the numbers of usable next hops of the default routes by their priorities.
// Routes differing only in TOS, or added with `ip route append`, have the same priority, so their next hops are summed.
// A route without usable next hops has 0.
func (c *routeCache) usableNexthopsOfDefaultRoutes() map[int]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	ret := make(map[int]int)
	for k, routes := range c.routes {
		if k.dst.Bits() != 0 {
			continue
		}
		ret[k.priority] += 0
		for _, r := range routes {
			for _, nh := range r.nexthops {
				if nh.isUsable() {
					ret[k.priority]++
				}
			}
		}
	}
	return ret
}
