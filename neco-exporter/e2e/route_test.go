package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
)

const routeHelperPod = "route-helper"

func getRoutePod(g Gomega) string {
	pods := kubectlGetSafe[corev1.PodList](g, "pod", nsOption, "-l=app.kubernetes.io/name=neco-node-route-exporter")
	g.Expect(pods.Items).To(HaveLen(1))
	return pods.Items[0].Name
}

// scrapeRoute scrapes the route collector, which serves on the host network.
func scrapeRoute(g Gomega) []byte {
	pods := kubectlGetSafe[corev1.PodList](g, "pod", nsOption, "-l=app.kubernetes.io/name=neco-node-route-exporter")
	g.Expect(pods.Items).To(HaveLen(1))
	return scrape(g, pods.Items[0].Status.HostIP+":8090")
}

// routeLogs returns the JSON logs of the route collector with the message.
func routeLogs(g Gomega, msg string) []map[string]any {
	stdout := kubectlSafe(g, nil, "logs", nsOption, getRoutePod(g))
	var ret []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	for sc.Scan() {
		var e map[string]any
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e["msg"] == msg {
			ret = append(ret, e)
		}
	}
	return ret
}

// ensureRouteHelper creates the helper Pod to change the routes of the node if it does not exist.
// The Pod is shared by the specs and deleted with the cluster.
func ensureRouteHelper() {
	Eventually(func(g Gomega) {
		kubectlSafe(g, nil, "apply", "-f", "testdata/route-helper-pod.yaml")
		kubectlSafe(g, nil, nsOption, "wait", "--for=condition=Ready", "pod/"+routeHelperPod, "--timeout=10s")
	}).Should(Succeed())
}

// logDelay returns the time from not_before to the time of the log.
func logDelay(g Gomega, e map[string]any) time.Duration {
	g.Expect(e).To(And(HaveKey("time"), HaveKey("not_before")))
	logged, err := time.Parse(time.RFC3339Nano, e["time"].(string))
	g.Expect(err).NotTo(HaveOccurred())
	notBefore, err := time.Parse(time.RFC3339Nano, e["not_before"].(string))
	g.Expect(err).NotTo(HaveOccurred())
	return logged.Sub(notBefore)
}

// onNode runs a shell script in the host network namespace of the node.
func onNode(g Gomega, script string) {
	kubectlSafe(g, nil, "exec", nsOption, routeHelperPod, "--", "sh", "-c", script)
}

func testRouteCollector() {
	// The test routes have larger metrics than the default route of the kind node, so they do not change the routing.
	const (
		testProto = "bird"

		testMetric  = "4242"
		routeParams = "default dev lo proto " + testProto + " metric " + testMetric
		// tosParams differs from routeParams only in TOS, which the kernel keeps as another route.
		tosParams = "default tos 0x10 dev lo proto " + testProto + " metric " + testMetric

		dummyLink   = "route-test"
		dummyMetric = "4243"

		unreachableMetric = "4244"
		unreachableParams = "unreachable default proto " + testProto + " metric " + unreachableMetric

		// resyncTimeout bounds the wait for the changes found only by the periodic dumps every 30 seconds.
		resyncTimeout = 45 * time.Second
	)

	It("should report the default route of the node", func() {
		Eventually(func(g Gomega) {
			output := scrapeRoute(g)

			health, ok := findMetricValue(g, output, `neco_node_collector_health{collector="route"} `)
			g.Expect(ok).To(BeTrue(), "health metric not found")
			g.Expect(health).To(BeNumerically("==", 1))

			present, ok := findMetricValue(g, output, fmt.Sprintf(`neco_node_route_default_present{node="%s"} `, getNodeName(g)))
			g.Expect(ok).To(BeTrue(), "default_present not found")
			g.Expect(present).To(BeNumerically("==", 1))
		}).Should(Succeed())
	})

	It("should record default routes added and deleted", func() {
		ensureRouteHelper()
		DeferCleanup(func() {
			_, _, _ = kubectl(nil, "exec", nsOption, routeHelperPod, "--", "sh", "-c",
				"ip route del "+routeParams+"; ip route del "+tosParams+"; true")
		})

		By("adding default routes differing only in TOS")
		Eventually(func(g Gomega) {
			onNode(g, "ip route replace "+routeParams+" && ip route replace "+tosParams)
		}).Should(Succeed())

		Eventually(func(g Gomega) {
			output := scrapeRoute(g)
			node := getNodeName(g)

			nexthops, ok := findMetricValue(g, output,
				fmt.Sprintf(`neco_node_route_default_nexthops{metric="%s",node="%s"} `, testMetric, node))
			g.Expect(ok).To(BeTrue(), "default_nexthops of the test routes not found")
			g.Expect(nexthops).To(BeNumerically("==", 2), "the next hops of the routes are not summed")
		}).Should(Succeed())

		By("deleting the default routes")
		Eventually(func(g Gomega) {
			onNode(g, "{ ! ip route show "+routeParams+" | grep -q . || ip route del "+routeParams+"; } && "+
				"{ ! ip route show "+tosParams+" | grep -q . || ip route del "+tosParams+"; }")
		}).Should(Succeed())

		Eventually(func(g Gomega) {
			output := scrapeRoute(g)
			node := getNodeName(g)

			deleted, ok := findMetricValue(g, output,
				fmt.Sprintf(`neco_node_route_changes_total{default="true",node="%s",op="delete",protocol="%s"} `, node, testProto))
			g.Expect(ok).To(BeTrue(), "changes_total of the deletion not found")
			g.Expect(deleted).To(BeNumerically(">=", 1))

			_, ok = findMetricValue(g, output,
				fmt.Sprintf(`neco_node_route_default_nexthops{metric="%s",node="%s"} `, testMetric, node))
			g.Expect(ok).To(BeFalse(), "default_nexthops of the deleted route still exists")

			// The node keeps its own default route.
			nodePresent, ok := findMetricValue(g, output, fmt.Sprintf(`neco_node_route_default_present{node="%s"} `, node))
			g.Expect(ok).To(BeTrue(), "default_present not found")
			g.Expect(nodePresent).To(BeNumerically("==", 1))
		}).Should(Succeed())
	})

	It("should report no next hops for a default route dropping the packets", func() {
		ensureRouteHelper()
		DeferCleanup(func() {
			_, _, _ = kubectl(nil, "exec", nsOption, routeHelperPod, "--", "sh", "-c", "ip route del "+unreachableParams+" || true")
		})

		By("adding an unreachable default route")
		Eventually(func(g Gomega) {
			onNode(g, "ip route replace "+unreachableParams)
		}).Should(Succeed())

		Eventually(func(g Gomega) {
			nexthops, ok := findMetricValue(g, scrapeRoute(g),
				fmt.Sprintf(`neco_node_route_default_nexthops{metric="%s",node="%s"} `, unreachableMetric, getNodeName(g)))
			g.Expect(ok).To(BeTrue(), "default_nexthops of the unreachable route not found")
			g.Expect(nexthops).To(BeNumerically("==", 0))
		}).Should(Succeed())
	})

	It("should count the next hops of the default routes", func() {
		ensureRouteHelper()
		// The multipath route uses links 0 and 1, and the route appended to it uses link 2.
		links := []string{dummyLink + "0", dummyLink + "1", dummyLink + "2"}
		DeferCleanup(func() {
			for _, l := range links {
				_, _, _ = kubectl(nil, "exec", nsOption, routeHelperPod, "--", "ip", "link", "del", l)
			}
		})
		nexthopsPrefix := func(g Gomega) string {
			return fmt.Sprintf(`neco_node_route_default_nexthops{metric="%s",node="%s"} `, dummyMetric, getNodeName(g))
		}
		changesPrefix := func(g Gomega, op string) string {
			return fmt.Sprintf(`neco_node_route_changes_total{default="true",node="%s",op="%s",protocol="%s"} `, getNodeName(g), op, testProto)
		}
		expectNexthops := func(g Gomega, want int) {
			nexthops, ok := findMetricValue(g, scrapeRoute(g), nexthopsPrefix(g))
			g.Expect(ok).To(BeTrue(), "default_nexthops of the test route not found")
			g.Expect(nexthops).To(BeNumerically("==", want))
		}

		By("adding a single-path default route")
		Eventually(func(g Gomega) {
			for _, l := range links {
				onNode(g, fmt.Sprintf("{ ip link show %[1]s >/dev/null 2>&1 || ip link add %[1]s type dummy; } && ip link set %[1]s up", l))
			}
			onNode(g, fmt.Sprintf("ip route replace default proto %s metric %s dev %s", testProto, dummyMetric, links[0]))
		}).Should(Succeed())
		var replacedBefore float64
		Eventually(func(g Gomega) {
			expectNexthops(g, 1)
			replacedBefore, _ = findMetricValue(g, scrapeRoute(g), changesPrefix(g, "replace"))
		}).Should(Succeed())

		By("replacing it with a multipath route")
		Eventually(func(g Gomega) {
			onNode(g, fmt.Sprintf("ip route replace default proto %s metric %s nexthop dev %s nexthop dev %s",
				testProto, dummyMetric, links[0], links[1]))
		}).Should(Succeed())
		Eventually(func(g Gomega) {
			expectNexthops(g, 2)
			replaced, _ := findMetricValue(g, scrapeRoute(g), changesPrefix(g, "replace"))
			g.Expect(replaced).To(BeNumerically(">", replacedBefore), "the replacement is not counted")
		}).Should(Succeed())

		By("appending a single-path route with the same metric")
		Eventually(func(g Gomega) {
			appended := fmt.Sprintf("default proto %s metric %s dev %s", testProto, dummyMetric, links[2])
			onNode(g, fmt.Sprintf("ip route show %[1]s | grep -q . || ip route append %[1]s", appended))
		}).Should(Succeed())
		Eventually(func(g Gomega) {
			expectNexthops(g, 3)
		}).Should(Succeed())

		By("setting link 1 down and the carrier of link 2 off, which mark the next hops dead and linkdown without notifications")
		var deletedBefore float64
		Eventually(func(g Gomega) {
			deletedBefore, _ = findMetricValue(g, scrapeRoute(g), changesPrefix(g, "delete"))
			onNode(g, fmt.Sprintf("ip link set %s down && ip link set %s carrier off", links[1], links[2]))
		}).Should(Succeed())
		// The periodic dump finds them.
		Eventually(func(g Gomega) {
			expectNexthops(g, 1)
		}).WithTimeout(resyncTimeout).Should(Succeed())

		By("setting links 0 and 2 down, which remove the routes without notifications")
		Eventually(func(g Gomega) {
			onNode(g, fmt.Sprintf("ip link set %s down && ip link set %s down", links[0], links[2]))
		}).Should(Succeed())
		Eventually(func(g Gomega) {
			output := scrapeRoute(g)
			_, ok := findMetricValue(g, output, nexthopsPrefix(g))
			g.Expect(ok).To(BeFalse(), "default_nexthops of the removed routes still exists")

			deleted, _ := findMetricValue(g, output, changesPrefix(g, "delete"))
			g.Expect(deleted).To(BeNumerically("==", deletedBefore), "the removal was notified")
		}).WithTimeout(resyncTimeout).Should(Succeed())
	})

	It("should log when the node loses its default route and when it comes back", func() {
		ensureRouteHelper()
		By("deleting the default route of the node for a few seconds")
		// The script restores the route even if it fails in the middle, as the node needs it.
		Eventually(func(g Gomega) {
			onNode(g, `set -e
saved=$(ip -4 route show default table main)
[ "$(echo "$saved" | wc -l)" -eq 1 ]
trap 'ip route replace $saved' EXIT
ip route del $saved
sleep 3`)
		}).Should(Succeed())

		Eventually(func(g Gomega) {
			lost := routeLogs(g, "default route is missing")
			g.Expect(lost).NotTo(BeEmpty(), "the loss is not logged")
			l := lost[len(lost)-1]
			g.Expect(l).To(HaveKeyWithValue("level", "WARN"))
			g.Expect(l).To(HaveKeyWithValue("detected_by", "notification"))
			// The notification triggers a dump within a second, so the loss is logged soon after it happened.
			g.Expect(logDelay(g, l)).To(BeNumerically("<", 2*time.Second))

			// Every notification of default routes is logged.
			changes := routeLogs(g, "default route changed")
			g.Expect(changes).To(ContainElement(And(
				HaveKeyWithValue("op", "delete"),
				HaveKeyWithValue("metric", BeNumerically("==", 0)),
				HaveKeyWithValue("type", "unicast"),
				HaveKeyWithValue("nexthops", ConsistOf(MatchRegexp(`^via \d+\.\d+\.\d+\.\d+ ifindex \d+$`))),
			)))
			g.Expect(changes).To(ContainElement(And(HaveKeyWithValue("op", "add"), HaveKeyWithValue("metric", BeNumerically("==", 0)))))

			restored := routeLogs(g, "default route is restored")
			g.Expect(restored).NotTo(BeEmpty(), "the restoration is not logged")
			e := restored[len(restored)-1]
			g.Expect(e).To(HaveKeyWithValue("level", "INFO"))
			g.Expect(e).To(HaveKeyWithValue("detected_by", "notification"))
			g.Expect(logDelay(g, e)).To(BeNumerically("<", 2*time.Second))
		}).Should(Succeed())

		Eventually(func(g Gomega) {
			output := scrapeRoute(g)
			node := getNodeName(g)

			present, ok := findMetricValue(g, output, fmt.Sprintf(`neco_node_route_default_present{node="%s"} `, node))
			g.Expect(ok).To(BeTrue(), "default_present not found")
			g.Expect(present).To(BeNumerically("==", 1))
		}).Should(Succeed())
	})
}
