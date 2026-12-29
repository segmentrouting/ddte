// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"context"
	"flag"
	"fmt"
	"sort"
	"strconv"
	"strings"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// associationTypes maps the --association values to the API's types.
var associationTypes = map[string]commonpb.AssociationType{
	"disjoint":  commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT,
	"co-routed": commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED,
}

func runColor(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: color takes list, get, set or delete", errUsage)
	}
	verb := args[0]
	var c common
	fs := newFlags("color "+verb, o, &c)
	var tpl, assoc string
	var setup, hold uint
	var bandwidth uint64
	if verb == "set" {
		fs.StringVar(&tpl, "intent-template", "", "the intent template the color maps to")
		fs.UintVar(&setup, "setup-priority", 0, "default reservation setup priority, 0 to 7")
		fs.UintVar(&hold, "hold-priority", 0, "default reservation hold priority, 0 to 7 (never weaker than setup)")
		fs.Uint64Var(&bandwidth, "bandwidth", 0, "default bandwidth to reserve, in bit/s")
		fs.StringVar(&assoc, "association", "", "default association type: disjoint or co-routed")
	}
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	colorArg := func() (uint32, error) {
		if len(pos) != 1 {
			return 0, fmt.Errorf("%w: color %s takes one COLOR", errUsage, verb)
		}
		n, err := strconv.ParseUint(pos[0], 10, 32)
		if err != nil || n == 0 {
			return 0, fmt.Errorf("%w: COLOR must be a number from 1 to 4294967295, not %q", errUsage, pos[0])
		}
		return uint32(n), nil
	}

	switch verb {
	case "list":
		if len(pos) != 0 {
			return fmt.Errorf("%w: color list takes no arguments", errUsage)
		}
		return colorCall(o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.ListColors(ctx, &registrypb.ListColorsRequest{})
			if err != nil {
				return fmt.Errorf("list colors: %w", err)
			}
			es := r.GetEntries()
			sort.Slice(es, func(i, j int) bool { return es[i].GetColor() < es[j].GetColor() })
			if c.output == "json" {
				return printList(o.Out, es)
			}
			rows := make([][]string, 0, len(es))
			for _, e := range es {
				rows = append(rows, []string{strconv.FormatUint(uint64(e.GetColor()), 10), e.GetTemplateName(),
					optNum(e.DefaultReservationSetupPriority), optNum(e.DefaultReservationHoldPriority),
					optBps(e.DefaultBandwidthBps), assocName(e.GetDefaultAssociationType())})
			}
			table(o.Out, []string{"COLOR", "INTENT-TEMPLATE", "SETUP", "HOLD", "BANDWIDTH", "ASSOCIATION"}, rows)
			return nil
		})
	case "get":
		n, err := colorArg()
		if err != nil {
			return err
		}
		return colorCall(o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.GetColor(ctx, &registrypb.GetColorRequest{Color: n})
			if err != nil {
				return fmt.Errorf("get color: %w", err)
			}
			return printOne(o.Out, r.GetEntry())
		})
	case "set":
		n, err := colorArg()
		if err != nil {
			return err
		}
		if tpl == "" {
			return fmt.Errorf("%w: color set needs --intent-template", errUsage)
		}
		e := &registrypb.ColorEntry{Color: n, TemplateName: tpl}
		if given["setup-priority"] {
			v := uint32(setup)
			e.DefaultReservationSetupPriority = &v
		}
		if given["hold-priority"] {
			v := uint32(hold)
			e.DefaultReservationHoldPriority = &v
		}
		if given["bandwidth"] {
			e.DefaultBandwidthBps = &bandwidth
		}
		if assoc != "" {
			t, ok := associationTypes[strings.ToLower(assoc)]
			if !ok {
				return fmt.Errorf("%w: --association must be disjoint or co-routed, not %q", errUsage, assoc)
			}
			e.DefaultAssociationType = t
		}
		return colorCall(o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.SetColor(ctx, &registrypb.SetColorRequest{Entry: e})
			if err != nil {
				return fmt.Errorf("set color: %w", err)
			}
			if c.output == "json" {
				return printOne(o.Out, r.GetEntry())
			}
			_, _ = fmt.Fprintf(o.Out, "color %d set to intent template %s\n", n, tpl)
			return nil
		})
	case "delete":
		n, err := colorArg()
		if err != nil {
			return err
		}
		return colorCall(o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			if _, err := cl.DeleteColor(ctx, &registrypb.DeleteColorRequest{Color: n}); err != nil {
				return fmt.Errorf("delete color: %w", err)
			}
			_, _ = fmt.Fprintf(o.Out, "color %d deleted\n", n)
			return nil
		})
	}
	return fmt.Errorf("%w: unknown color verb %q", errUsage, verb)
}

func colorCall(o Options, c common, f func(registrypb.IntentTemplateServiceClient) error) error {
	conn, closeConn, err := connect(o, c, c.registry, true)
	if err != nil {
		return err
	}
	defer closeConn()
	return f(registrypb.NewIntentTemplateServiceClient(conn))
}

func optNum(v *uint32) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatUint(uint64(*v), 10)
}

func optBps(v *uint64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatUint(*v, 10)
}

func assocName(t commonpb.AssociationType) string {
	for name, v := range associationTypes {
		if v == t {
			return name
		}
	}
	return "-"
}
