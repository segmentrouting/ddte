// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"

	"gopkg.in/yaml.v3"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// intentTemplateFile is the YAML form of an intent template for -f.
type intentTemplateFile struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	NodeFilter  string   `yaml:"node-filter"`
	LinkFilter  string   `yaml:"link-filter"`
	Cost        string   `yaml:"cost"`
	FlexAlgo    uint32   `yaml:"flex-algo"`
	Waypoints   []string `yaml:"waypoints"`
	Exact       bool     `yaml:"exact"`
}

func (f intentTemplateFile) proto() *registrypb.IntentTemplate {
	return &registrypb.IntentTemplate{
		Name: f.Name, Description: f.Description, NodeFilter: f.NodeFilter, LinkFilter: f.LinkFilter,
		Cost: f.Cost, FlexAlgo: f.FlexAlgo, WaypointNodeKeys: f.Waypoints, Exact: f.Exact,
	}
}

// stringsFlag collects a repeated flag.
type stringsFlag []string

func (s *stringsFlag) String() string     { return fmt.Sprint(*s) }
func (s *stringsFlag) Set(v string) error { *s = append(*s, v); return nil }

func runIntentTemplate(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: intent-template takes list, get, create or delete", errUsage)
	}
	verb := args[0]
	var c common
	fs := newFlags("intent-template "+verb, o, &c)
	var pf intentTemplateFile
	var file string
	var waypoints stringsFlag
	if verb == "create" {
		fs.StringVar(&file, "f", "", "read the intent template from a YAML file")
		fs.StringVar(&pf.Description, "description", "", "what the intent template is for")
		fs.StringVar(&pf.NodeFilter, "node-filter", "", "CEL: nodes for which it is false are excluded")
		fs.StringVar(&pf.LinkFilter, "link-filter", "", "CEL: links for which it is false are excluded")
		fs.StringVar(&pf.Cost, "cost", "", "CEL: the link cost (default: the IGP metric)")
		var fa uint
		fs.UintVar(&fa, "flex-algo", 0, "use this Flex-Algo's paths (natural routing) when no filter or cost is given")
		fs.Var(&waypoints, "waypoint", "a node key the path must traverse, in order; repeat for more")
		fs.BoolVar(&pf.Exact, "exact", false, "enforce the path hop by hop (compliance constraints)")
		pos, err := parse(fs, args[1:])
		if err != nil {
			return err
		}
		pf.FlexAlgo = uint32(fa)
		pf.Waypoints = waypoints
		switch {
		case file != "" && len(pos) == 0:
			raw, err := o.ReadFile(file)
			if err != nil {
				return fmt.Errorf("read %s: %w", file, err)
			}
			dec := yaml.NewDecoder(bytes.NewReader(raw))
			dec.KnownFields(true)
			pf = intentTemplateFile{}
			if err := dec.Decode(&pf); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		case file == "" && len(pos) == 1:
			pf.Name = pos[0]
		default:
			return fmt.Errorf("%w: intent-template create takes a NAME or -f FILE", errUsage)
		}
		return intentTemplateCall(ctx, o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.CreateIntentTemplate(ctx, &registrypb.CreateIntentTemplateRequest{IntentTemplate: pf.proto()})
			if err != nil {
				return fmt.Errorf("create intent_template: %w", err)
			}
			if c.output == "json" {
				return printOne(o.Out, r.GetIntentTemplate())
			}
			_, _ = fmt.Fprintf(o.Out, "intent template %s created\n", r.GetIntentTemplate().GetName())
			for _, w := range r.GetWarnings() {
				_, _ = fmt.Fprintf(o.Err, "warning: %s\n", w)
			}
			return nil
		})
	}

	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	switch verb {
	case "list":
		if len(pos) != 0 {
			return fmt.Errorf("%w: intent-template list takes no arguments", errUsage)
		}
		return intentTemplateCall(ctx, o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.ListIntentTemplates(ctx, &registrypb.ListIntentTemplatesRequest{})
			if err != nil {
				return fmt.Errorf("list intent_templates: %w", err)
			}
			ps := r.GetIntentTemplates()
			sort.Slice(ps, func(i, j int) bool { return ps[i].GetName() < ps[j].GetName() })
			if c.output == "json" {
				return printList(o.Out, ps)
			}
			rows := make([][]string, 0, len(ps))
			for _, p := range ps {
				fa := "-"
				if p.GetFlexAlgo() != 0 {
					fa = strconv.Itoa(int(p.GetFlexAlgo()))
				}
				rows = append(rows, []string{p.GetName(), fa, dash(p.GetNodeFilter()), dash(p.GetLinkFilter()), dash(p.GetCost()), dash(p.GetDescription())})
			}
			table(o.Out, []string{"NAME", "FLEX-ALGO", "NODE-FILTER", "LINK-FILTER", "COST", "DESCRIPTION"}, rows)
			return nil
		})
	case "get":
		if len(pos) != 1 {
			return fmt.Errorf("%w: intent-template get takes one NAME", errUsage)
		}
		return intentTemplateCall(ctx, o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			r, err := cl.GetIntentTemplate(ctx, &registrypb.GetIntentTemplateRequest{Name: pos[0]})
			if err != nil {
				return fmt.Errorf("get intent_template: %w", err)
			}
			// An intent template is a handful of fields; JSON reads fine either way.
			return printOne(o.Out, r.GetIntentTemplate())
		})
	case "delete":
		if len(pos) != 1 {
			return fmt.Errorf("%w: intent-template delete takes one NAME", errUsage)
		}
		return intentTemplateCall(ctx, o, c, func(cl registrypb.IntentTemplateServiceClient) error {
			if _, err := cl.DeleteIntentTemplate(ctx, &registrypb.DeleteIntentTemplateRequest{Name: pos[0]}); err != nil {
				return fmt.Errorf("delete intent_template: %w", err)
			}
			_, _ = fmt.Fprintf(o.Out, "intent template %s deleted\n", pos[0])
			return nil
		})
	}
	return fmt.Errorf("%w: unknown intent-template verb %q", errUsage, verb)
}

func intentTemplateCall(_ context.Context, o Options, c common, f func(registrypb.IntentTemplateServiceClient) error) error {
	conn, closeConn, err := connect(o, c, c.registry, true)
	if err != nil {
		return err
	}
	defer closeConn()
	return f(registrypb.NewIntentTemplateServiceClient(conn))
}
