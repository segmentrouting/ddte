// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
)

// runPath asks a TE agent for a path, as an endpoint would, and prints the
// instruction. It programs nothing: that is the endpoint agent's job. The lease
// it holds lapses on its own, since nothing renews it.
func runPath(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 || args[0] != "request" {
		return fmt.Errorf("%w: path takes the verb request", errUsage)
	}
	var c common
	fs := newFlags("path request", o, &c)
	var intentTemplate, source string
	var bandwidth uint64
	var depth uint
	fs.StringVar(&intentTemplate, "intent-template", "", "the intent template to compute under (required)")
	fs.StringVar(&source, "source", "", "the source address the path is for (required)")
	fs.Uint64Var(&bandwidth, "bandwidth", 0, "bits per second to ask for; 0 asks for none")
	fs.UintVar(&depth, "max-sid-depth", 8, "the SID depth to declare")
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("%w: path request takes one DESTINATION: an address, a prefix or a service name", errUsage)
	}
	if intentTemplate == "" || source == "" {
		return fmt.Errorf("%w: path request needs --intent-template and --source", errUsage)
	}
	if _, err := netip.ParseAddr(source); err != nil {
		return fmt.Errorf("%w: --source %q is not an address", errUsage, source)
	}
	req := &endpointpb.PathRequest{
		RequestId:   "ddtectl-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		Destination: destination(pos[0]),
		Template:    &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: intentTemplate}},
	}
	if bandwidth > 0 {
		req.BandwidthBps = &bandwidth
	}
	conn, closeConn, err := connect(o, c, c.agent, false)
	if err != nil {
		return err
	}
	defer closeConn()

	resp, err := endpointpb.NewEndpointServiceClient(conn).RequestPath(ctx, &endpointpb.RequestPathRequest{
		// The CLI declares what a Linux host can do, so the answer is one the
		// Linux agent could program.
		Capabilities: &commonpb.Capabilities{
			MaxSidDepth: uint32(depth),
			UsidModes:   []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA},
		},
		SourceAddresses: []string{source},
		Request:         req,
	})
	if err != nil {
		return fmt.Errorf("request path: %w", err)
	}
	out := resp.GetResponse()
	if e := out.GetError(); e != nil {
		if c.output == "json" {
			_ = printOne(o.Out, e)
		}
		return fmt.Errorf("no path: %s: %s", strings.TrimPrefix(e.GetReason().String(), "REASON_"), e.GetMessage())
	}
	res := out.GetResult()
	if c.output == "json" {
		return printOne(o.Out, res)
	}
	printPath(o, res)
	return nil
}

// destination reads an address, a prefix or a service name.
func destination(s string) *commonpb.Destination {
	if _, err := netip.ParseAddr(s); err == nil {
		return &commonpb.Destination{Target: &commonpb.Destination_Address{Address: s}}
	}
	if _, err := netip.ParsePrefix(s); err == nil {
		return &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: s}}
	}
	return &commonpb.Destination{Target: &commonpb.Destination_ServiceName{ServiceName: s}}
}

func printPath(o Options, r *commonpb.PathResult) {
	w := o.Out
	_, _ = fmt.Fprintf(w, "Destination prefix:  %s\n", dash(r.GetDestinationPrefix()))
	_, _ = fmt.Fprintf(w, "Intent template:     %s\n", dash(r.GetIntentTemplate().GetName()))
	_, _ = fmt.Fprintf(w, "Path ID:             %s\n", r.GetPathId())
	for i, in := range r.GetPrimary() {
		s := in.GetSrv6()
		if s == nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "Instruction %d:       %s\n", i+1, strings.TrimPrefix(s.GetEncapFlavor().String(), "ENCAP_FLAVOR_"))
		_, _ = fmt.Fprintf(w, "  Outer destination: %s\n", s.GetOuterDestination())
		_, _ = fmt.Fprintf(w, "  Segments:          %s\n", strings.Join(s.GetSegments(), ", "))
		_, _ = fmt.Fprintf(w, "  SRH:               %s\n", srhText(len(s.GetSrh())))
	}
	if m := r.GetMetrics(); m != nil {
		_, _ = fmt.Fprintf(w, "Metrics:             igp %d, hops %d, delay %s\n", m.GetIgpMetric(), m.GetHopCount(), optUs(m.DelayUs))
	}
	if l := r.GetLease(); l != nil {
		_, _ = fmt.Fprintf(w, "Lease:               %s, expires %s\n", l.GetLeaseId(), l.GetExpiresAt().AsTime().Format(time.RFC3339))
	}
	_, _ = fmt.Fprintln(o.Err, "Nothing was programmed; the lease lapses unless an endpoint agent renews it.")
}

func srhText(n int) string {
	if n == 0 {
		return "none (a single carrier in the outer destination)"
	}
	return strconv.Itoa(n) + " bytes"
}
