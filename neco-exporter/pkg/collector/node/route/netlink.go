package route

import (
	"errors"
	"net/netip"
	"strconv"
	"sync"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const (
	// receiveBufferSize is the requested receive buffer of the notification socket.
	// The kernel caps it at net.core.rmem_max.
	receiveBufferSize = 4 << 20

	// queueSize is the size of the channel of route notifications from the netlink socket.
	// It is large, so that a slow consumer does not make the socket overflow.
	queueSize = 4096
)

// Values of notification.op, also used as the label values of op in changes_total.
const (
	opAdd     = "add"
	opReplace = "replace"
	opDelete  = "delete"
)

// route is an IPv4 route in the main table.
type route struct {
	dst      netip.Prefix
	tos      int
	priority int
	protocol string
	// typ is the type of the route, e.g. unicast or blackhole.
	typ string
	// nexthops is empty for the types other than unicast, as they do not forward packets.
	nexthops []nexthop
}

func (r *route) isDefault() bool {
	return r.dst.Bits() == 0
}

type nexthop struct {
	gw        netip.Addr // invalid if the next hop has no gateway
	linkIndex int
	dead      bool
	linkdown  bool
}

// isUsable returns false if the kernel marked the next hop dead or linkdown, as `ip route` shows.
// The kernel keeps such next hops in multipath routes, without notifications, while their devices are down.
func (nh nexthop) isUsable() bool {
	return !nh.dead && !nh.linkdown
}

// String formats the next hop for logs, like `ip route` does.
func (nh nexthop) String() string {
	s := "ifindex " + strconv.Itoa(nh.linkIndex)
	if nh.gw.IsValid() {
		s = "via " + nh.gw.String() + " " + s
	}
	if nh.dead {
		s += " dead"
	}
	if nh.linkdown {
		s += " linkdown"
	}
	return s
}

// notification is a change of an IPv4 route in the main table notified by the kernel.
type notification struct {
	op    string
	route route
}

// listMainTableRoutes dumps the IPv4 routes in the main table.
// If the table changes during the dump, it returns an error wrapping [netlink.ErrDumpInterrupted].
func listMainTableRoutes() ([]route, error) {
	nlRoutes, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Table: unix.RT_TABLE_MAIN}, netlink.RT_FILTER_TABLE)
	routes := make([]route, 0, len(nlRoutes))
	for i := range nlRoutes {
		routes = append(routes, parseNetlinkRoute(&nlRoutes[i]))
	}
	return routes, err
}

// subscription receives the notifications of IPv4 and IPv6 routes from the kernel.
type subscription struct {
	// updates is closed when the subscription stops.
	updates chan netlink.RouteUpdate
	done    chan struct{}

	mu  sync.Mutex
	err error
}

// subscribeRouteUpdates starts receiving the notifications. The caller must call unsubscribe.
func subscribeRouteUpdates() (*subscription, error) {
	s := &subscription{
		updates: make(chan netlink.RouteUpdate, queueSize),
		done:    make(chan struct{}),
	}
	err := netlink.RouteSubscribeWithOptions(s.updates, s.done, netlink.RouteSubscribeOptions{
		ErrorCallback:     s.recordError,
		ReceiveBufferSize: receiveBufferSize,
	})
	if err != nil {
		close(s.done)
		return nil, err
	}
	return s, nil
}

func (s *subscription) recordError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// errorThatStopped returns the error that stopped the subscription after updates is closed,
// e.g. ENOBUFS when the receive buffer overflowed.
func (s *subscription) errorThatStopped() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err == nil {
		return errors.New("subscription closed")
	}
	return s.err
}

// unsubscribe stops the subscription.
func (s *subscription) unsubscribe() {
	close(s.done)
	// The library stops when done is closed, but it may be blocked sending to the full channel.
	// Drain the channel until the library closes it.
	go func() {
		for range s.updates {
		}
	}()
}

// parseNetlinkRouteUpdate parses a notification of a route.
// It returns false for routes other than IPv4 routes in the main table.
func parseNetlinkRouteUpdate(u *netlink.RouteUpdate) (notification, bool) {
	r := &u.Route
	if r.Family != unix.AF_INET || r.Table != unix.RT_TABLE_MAIN {
		return notification{}, false
	}

	var op string
	switch {
	case u.Type == unix.RTM_DELROUTE:
		op = opDelete
	case u.Type != unix.RTM_NEWROUTE:
		return notification{}, false
	case u.NlFlags&unix.NLM_F_REPLACE != 0:
		op = opReplace
	default:
		op = opAdd
	}
	return notification{op: op, route: parseNetlinkRoute(r)}, true
}

func parseNetlinkAddr(ip []byte) netip.Addr {
	addr, _ := netip.AddrFromSlice(ip)
	return addr.Unmap()
}

func parseNetlinkNexthop(gw []byte, linkIndex, flags int) nexthop {
	return nexthop{
		gw:        parseNetlinkAddr(gw),
		linkIndex: linkIndex,
		dead:      flags&unix.RTNH_F_DEAD != 0,
		linkdown:  flags&unix.RTNH_F_LINKDOWN != 0,
	}
}

// routeTypes names the route types shown by `ip route`.
var routeTypes = map[int]string{
	unix.RTN_UNICAST:     "unicast",
	unix.RTN_BLACKHOLE:   "blackhole",
	unix.RTN_UNREACHABLE: "unreachable",
	unix.RTN_PROHIBIT:    "prohibit",
	unix.RTN_THROW:       "throw",
}

func parseNetlinkRouteType(typ int) string {
	if s, ok := routeTypes[typ]; ok {
		return s
	}
	return strconv.Itoa(typ)
}

func parseNetlinkRoute(r *netlink.Route) route {
	ret := route{
		dst:      netip.PrefixFrom(netip.IPv4Unspecified(), 0),
		tos:      r.Tos,
		priority: r.Priority,
		protocol: r.Protocol.String(),
		typ:      parseNetlinkRouteType(r.Type),
	}
	if r.Dst != nil {
		ones, _ := r.Dst.Mask.Size()
		ret.dst = netip.PrefixFrom(parseNetlinkAddr(r.Dst.IP), ones)
	}
	if r.Type != unix.RTN_UNICAST {
		// e.g. `ip route add unreachable default`, which drops the packets.
		return ret
	}

	if len(r.MultiPath) == 0 {
		// The next hop of a single-path route is in the route itself, including its flags.
		ret.nexthops = []nexthop{parseNetlinkNexthop(r.Gw, r.LinkIndex, r.Flags)}
		return ret
	}
	ret.nexthops = make([]nexthop, 0, len(r.MultiPath))
	for _, nh := range r.MultiPath {
		ret.nexthops = append(ret.nexthops, parseNetlinkNexthop(nh.Gw, nh.LinkIndex, nh.Flags))
	}
	return ret
}
