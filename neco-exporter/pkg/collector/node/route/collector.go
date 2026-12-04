// Package route reports the IPv4 default routes in the node's main routing table and changes of the IPv4 routes.
// It watches route notifications from the kernel, so that it detects changes shorter than the collection interval.
package route

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/cybozu/neco-containers/neco-exporter/pkg/constants"
	"github.com/cybozu/neco-containers/neco-exporter/pkg/exporter"
)

const (
	nodeNameEnv = "NODE_NAME"

	// maxDumpAge is the maximum age of the last successful dump.
	// Setup fails if the first dump does not succeed within it, and Collect fails if the last one is older,
	// so that collector_health tells when the routes are stale.
	// It gives the informer time to recover from transient failures, as it retries a failed dump every second.
	maxDumpAge = 2 * resyncInterval
)

// routeCollector reports the state of the route informer.
type routeCollector struct {
	node     string
	informer *routeInformer
}

var _ exporter.Collector = &routeCollector{}

// NewCollector returns a node-scope collector of the IPv4 default routes.
// The Pod must run in the host network namespace to watch the node's routing table.
func NewCollector() exporter.Collector {
	return &routeCollector{}
}

func (c *routeCollector) Scope() string {
	return constants.ScopeNode
}

func (c *routeCollector) MetricsPrefix() string {
	return "route"
}

func (c *routeCollector) IsLeaderMetrics() bool {
	return false
}

func (c *routeCollector) Setup(ctx context.Context) error {
	node := os.Getenv(nodeNameEnv)
	if node == "" {
		return fmt.Errorf("%s environment variable is not set", nodeNameEnv)
	}
	c.node = node

	// The collectors are created before main sets the default logger, so get it here.
	c.informer = newRouteInformer(slog.Default())
	c.informer.startWatchingRoutes(ctx)

	// Wait for the first dump, so that the first collection, which runs right after Setup, reports the routes.
	select {
	case <-c.informer.waitForFirstDump():
		return nil
	case <-time.After(maxDumpAge):
		return fmt.Errorf("routes were not listed within %v", maxDumpAge)
	case <-ctx.Done():
		// The exporter is stopping. It is not a failure of the collector.
		return nil
	}
}

func (c *routeCollector) Collect(_ context.Context) ([]*exporter.Metric, error) {
	s := c.informer.snapshot()
	if s.dumpedAt.IsZero() {
		return nil, errors.New("routes have not been listed yet")
	}
	if age := time.Since(s.dumpedAt); age > maxDumpAge {
		return nil, fmt.Errorf("routes have not been listed for %v", age.Truncate(time.Second))
	}

	present := 0.0
	if len(s.defaultNexthops) > 0 {
		present = 1
	}
	ret := []*exporter.Metric{{
		Name:   "default_present",
		Labels: map[string]string{"node": c.node},
		Value:  present,
	}}

	for priority, n := range s.defaultNexthops {
		ret = append(ret, &exporter.Metric{
			Name:   "default_nexthops",
			Labels: map[string]string{"node": c.node, "metric": strconv.Itoa(priority)},
			Value:  float64(n),
		})
	}

	for l, v := range s.changes {
		ret = append(ret, &exporter.Metric{
			Name: "changes_total",
			Labels: map[string]string{
				"node":     c.node,
				"protocol": l.protocol,
				"op":       l.op,
				"default":  strconv.FormatBool(l.isDefault),
			},
			Value: v,
		})
	}
	return ret, nil
}
