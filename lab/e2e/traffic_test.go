// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The lab's containers are named by containerlab: clab-<lab>-<node>.
const (
	labName = "ddte-e2e"
	// bridgeGateway is the address of the lab's management bridge on the
	// machine running the test: where the containers reach the TE agent.
	bridgeGateway = "172.31.9.1"
	agentBinEnv   = "DDTE_E2E_AGENT_BIN"
)

// sameSet reports whether two lists hold the same strings, in any order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// agentCmdline matches the agent's command line. Matching the process name
// would fail: the kernel keeps only 15 characters of it.
const agentCmdline = "^ddte-agent-linux "

func container(node string) string { return "clab-" + labName + "-" + node }

// docker runs a docker command and returns its combined output.
func docker(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func mustDocker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := docker(t.Context(), args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func inNode(t *testing.T, node string, cmd ...string) (string, error) {
	t.Helper()
	return docker(t.Context(), append([]string{"exec", container(node)}, cmd...)...)
}

// tcpdump line shapes. A packet the router forwards unchanged prints
// "IP6 src > dst: ICMP6, echo request"; one in a seg6 tunnel prints the outer
// header first, then the packet inside it.
var (
	plainEcho = regexp.MustCompile(`IP6 \S+ > ` + regexp.QuoteMeta(HostBAddr) + `: ICMP6, echo request`)
	outerDest = regexp.MustCompile(`IP6 [0-9a-f:]+ > ([0-9a-f:]+): IP6 ` + regexp.QuoteMeta(HostASource) + ` > ` + regexp.QuoteMeta(HostBAddr))
)

// capture is a tcpdump running in a router, line buffered into memory.
type capture struct {
	node string
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  bytes.Buffer
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Write(p)
}

func (c *capture) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// seen lists the distinct outer destinations of tunnelled echo requests, and
// whether an untunnelled echo request was seen.
func (c *capture) seen() (outer []string, plain bool) {
	txt := c.text()
	have := map[string]bool{}
	for _, m := range outerDest.FindAllStringSubmatch(txt, -1) {
		if !have[m[1]] {
			have[m[1]] = true
			outer = append(outer, m[1])
		}
	}
	return outer, plainEcho.MatchString(txt)
}

// startCapture records, on every interface of a router, the echo requests from
// host-a and anything in an IPv6-in-IPv6 tunnel. timeout in the container
// bounds the capture if the test dies before stopping it.
func startCapture(t *testing.T, node string) *capture {
	t.Helper()
	c := &capture{node: node}
	filter := "ip6[6] == 41 or (icmp6 and (ip6[40] == 128 or ip6[40] == 129))"
	c.cmd = exec.CommandContext(t.Context(), "docker", "exec", container(node), "timeout", "120", "tcpdump", "-n", "-l", "-i", "any", filter)
	c.cmd.Stdout, c.cmd.Stderr = c, c
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.cmd.Process.Kill(); _ = c.cmd.Wait() })
	eventually(t, "tcpdump on "+node, func() (bool, string) {
		return strings.Contains(c.text(), "listening on"), c.text()
	})
	return c
}

// runAgent starts ddte-agent-linux in host-a for a route file and returns a
// function that stops it, which also removes the routes it installed.
func runAgent(t *testing.T, s stack, routes string) (stop func()) {
	t.Helper()
	dir := t.TempDir()
	rf := filepath.Join(dir, "routes.yaml")
	if err := os.WriteFile(rf, []byte(routes), 0o600); err != nil {
		t.Fatal(err)
	}
	mustDocker(t, "cp", rf, container("host-a")+":/routes.yaml")
	// The endpoint's certificate is its identity; the TE agent's is checked against
	// the CA. The files are copied in, as the routes are.
	for src, dst := range map[string]string{s.Endpoint.Cert: "/tls-endpoint.pem", s.Endpoint.Key: "/tls-endpoint.key", s.Endpoint.CA: "/tls-ca.pem"} {
		mustDocker(t, "cp", src, container("host-a")+":"+dst)
	}
	mustDocker(t, "exec", "-d", container("host-a"), "sh", "-c",
		"exec ddte-agent-linux -agents "+s.Agent+" -tls-ca /tls-ca.pem -tls-cert /tls-endpoint.pem -tls-key /tls-endpoint.key -routes-file /routes.yaml"+
			" -source-addresses "+HostASource+" -endpoint-name host-a -retry-interval 1s -reconnect-delay 1s >/agent.log 2>&1")
	return func() {
		_, _ = inNode(t, "host-a", "pkill", "-TERM", "-f", agentCmdline)
		eventually(t, "the agent to stop", func() (bool, string) {
			_, err := inNode(t, "host-a", "pgrep", "-f", agentCmdline)
			return err != nil, "still running"
		})
	}
}

// report logs what each watched router saw, for whoever reads a passing run:
// the outer destinations of tunnelled echo requests, or a plain echo request.
func report(t *testing.T, watched ...*capture) {
	t.Helper()
	for _, c := range watched {
		outer, plain := c.seen()
		switch {
		case len(outer) > 0:
			t.Logf("%s saw tunnelled echo requests to %s", c.node, strings.Join(outer, ", "))
		case plain:
			t.Logf("%s saw plain echo requests (not tunnelled)", c.node)
		default:
			t.Logf("%s saw no echo requests", c.node)
		}
	}
}

func agentLog(t *testing.T) string {
	out, _ := inNode(t, "host-a", "cat", "/agent.log")
	return out
}

// ping sends three echo requests from host-a to host-b. If they are not
// answered it reports what every watched node saw, so a failure shows where the
// packets stopped.
func ping(t *testing.T, watched ...*capture) {
	t.Helper()
	out, err := inNode(t, "host-a", "ping", "-6", "-c", "3", "-W", "2", "-I", HostASource, HostBAddr)
	if err == nil {
		return
	}
	var sb strings.Builder
	for _, c := range watched {
		sb.WriteString("--- " + c.node + "\n" + c.text() + "\n")
	}
	for _, n := range []string{"r1", "r3", "r4", "r5"} {
		drops, _ := inNode(t, n, "sh", "-c", "grep -E 'Ip6(InHdrErrors|InAddrErrors|InNoRoutes|OutNoRoutes|InDiscards|OutDiscards) ' /proc/net/snmp6")
		sb.WriteString("--- " + n + " counters\n" + drops + "\n")
	}
	t.Fatalf("host-a cannot reach host-b: %v\n%s\n%s", err, out, sb.String())
}

// TestTrafficFollowsTheInstruction is the v0.1 exit criterion: a Linux host
// running the Linux agent asks for a path, programs a seg6 route, and packet
// capture on the transit routers shows the expected SIDs.
func TestTrafficFollowsTheInstruction(t *testing.T) {
	bin := os.Getenv(agentBinEnv)
	if bin == "" {
		t.Fatalf("set %s to a linux build of ddte-agent-linux", agentBinEnv)
	}
	if out, err := docker(t.Context(), "inspect", "-f", "{{.State.Running}}", container("host-a")); err != nil || out != "true" {
		t.Fatalf("the lab is not running (deploy lab/e2e/topology.yaml first): %v %s", err, out)
	}
	mustDocker(t, "cp", bin, container("host-a")+":/usr/local/bin/ddte-agent-linux")
	s := startStack(t, bridgeGateway)

	// Natural routing first: with no agent, host-a reaches host-b along the
	// IGP's best path, through r2, and nothing is tunnelled.
	t.Run("natural routing goes through r2", func(t *testing.T) {
		r2, r3, r4 := startCapture(t, "r2"), startCapture(t, "r3"), startCapture(t, "r4")
		ping(t, r2, r3, r4)
		eventually(t, "r2 to see the echo request", func() (bool, string) {
			_, plain := r2.seen()
			return plain, r2.text()
		})
		for _, c := range []*capture{r2, r3, r4} {
			if outer, _ := c.seen(); len(outer) > 0 {
				t.Errorf("%s saw a tunnel to %v with no agent running", c.node, outer)
			}
		}
		if _, plain := r3.seen(); plain {
			t.Errorf("r3 saw the echo request on the natural path")
		}
		report(t, r2, r3, r4)
	})

	route := func(intentTemplate string) string {
		return "routes:\n  - name: to-host-b\n    address: " + HostBAddr + "\n    intent_template: " + intentTemplate +
			"\n    interface: eth1\n    source: " + HostASource + "\n"
	}
	routeShown := func(t *testing.T, carrier string) {
		t.Helper()
		var route string
		defer func() { t.Logf("host-a route: %s", route) }()
		eventually(t, "the seg6 route on host-a", func() (bool, string) {
			out, _ := inNode(t, "host-a", "ip", "-6", "route", "show", "proto", "201")
			route = out
			return strings.Contains(out, "seg6") && strings.Contains(out, carrier), out + "\n" + agentLog(t)
		})
	}

	t.Run(IntentTemplateLowDelay, func(t *testing.T) {
		stop := runAgent(t, s, route(IntentTemplateLowDelay))
		defer stop()
		routeShown(t, CarrierLowDelay)
		r1, r2, r3, r4, r5 := startCapture(t, "r1"), startCapture(t, "r2"), startCapture(t, "r3"), startCapture(t, "r4"), startCapture(t, "r5")
		ping(t, r1, r2, r3, r4, r5)
		// No router on the way changes the destination: every algorithm 128
		// hop forwards the one uN toward r5.
		for _, c := range []*capture{r3, r4} {
			eventually(t, c.node+" to see the tunnel", func() (bool, string) {
				outer, _ := c.seen()
				return sameSet(outer, []string{CarrierLowDelay}), c.text()
			})
		}
		if outer, plain := r2.seen(); len(outer) > 0 || plain {
			t.Errorf("r2 saw the steered traffic: %v %v\n%s", outer, plain, r2.text())
		}
		report(t, r1, r2, r3, r4, r5)
	})

	t.Run(IntentTemplateAvoidR2, func(t *testing.T) {
		stop := runAgent(t, s, route(IntentTemplateAvoidR2))
		defer stop()
		routeShown(t, CarrierAvoidR2)
		r1, r2, r3, r4, r5 := startCapture(t, "r1"), startCapture(t, "r2"), startCapture(t, "r3"), startCapture(t, "r4"), startCapture(t, "r5")
		ping(t, r1, r2, r3, r4, r5)
		// r3 receives the carrier whole and sends it on shifted (the capture
		// is on every interface, so it sees both); r4 only ever sees what is
		// left of it.
		want := map[*capture][]string{r3: {CarrierAvoidR2, AfterR3}, r4: {AfterR3}}
		for c, dsts := range want {
			eventually(t, c.node+" to see the tunnel", func() (bool, string) {
				outer, _ := c.seen()
				return sameSet(outer, dsts), c.text()
			})
		}
		if outer, plain := r2.seen(); len(outer) > 0 || plain {
			t.Errorf("r2 saw the steered traffic: %v %v\n%s", outer, plain, r2.text())
		}
		report(t, r1, r2, r3, r4, r5)
	})

	// The operator labelled the links through r2 as crossing Belgium, through
	// the operator API, and this intent template excludes such links. The
	// traffic must take the same r3-r4 path as avoid-r2, with the same carrier.
	t.Run(IntentTemplateAvoidBelgium, func(t *testing.T) {
		stop := runAgent(t, s, route(IntentTemplateAvoidBelgium))
		defer stop()
		routeShown(t, CarrierAvoidBelgium)
		r1, r2, r3, r4, r5 := startCapture(t, "r1"), startCapture(t, "r2"), startCapture(t, "r3"), startCapture(t, "r4"), startCapture(t, "r5")
		ping(t, r1, r2, r3, r4, r5)
		want := map[*capture][]string{r3: {CarrierAvoidBelgium, AfterR3}, r4: {AfterR3}}
		for c, dsts := range want {
			eventually(t, c.node+" to see the tunnel", func() (bool, string) {
				outer, _ := c.seen()
				return sameSet(outer, dsts), c.text()
			})
		}
		// Nothing crosses the links labelled BEL: r2 sees no echo request,
		// tunnelled or not.
		if outer, plain := r2.seen(); len(outer) > 0 || plain {
			t.Errorf("r2 saw traffic that must avoid the links crossing %s: %v %v\n%s", AvoidedCountry, outer, plain, r2.text())
		}
		report(t, r1, r2, r3, r4, r5)
	})

	// With the agent stopped, its routes are gone and traffic is natural again.
	t.Run("the routes are removed when the agent stops", func(t *testing.T) {
		out, _ := inNode(t, "host-a", "ip", "-6", "route", "show", "proto", "201")
		if out != "" {
			t.Errorf("routes remain after the agent stopped:\n%s", out)
		}
	})
}
