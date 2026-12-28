package acp

import (
	"context"
	"regexp"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

var reasoningIDRe = regexp.MustCompile(`^(thought[-_]?level|reasoning[-_]?effort|reasoning[-_]?level|reasoning|effort|thinking[-_]?level|thinking[-_]?effort|thinking)$`)
var reasoningLabelRe = regexp.MustCompile(`(?i)\b(reasoning|thought|thinking|effort)\b`)

// ExtractCatalog inspects ACP session configOptions and extracts available models and reasoning efforts.
func ExtractCatalog(opts []acpsdk.SessionConfigOption) domain.ProviderCatalog {
	var cat domain.ProviderCatalog

	var modelOpt *acpsdk.SessionConfigOptionSelect
	var effortOpt *acpsdk.SessionConfigOptionSelect

	for i := range opts {
		sel := opts[i].Select
		if sel == nil {
			continue
		}
		category := ""
		if sel.Category != nil {
			category = strings.ToLower(string(*sel.Category))
		}
		idLower := strings.ToLower(string(sel.Id))

		if modelOpt == nil && (category == "model" || idLower == "model" || idLower == "models") {
			modelOpt = sel
			continue
		}
		if effortOpt == nil {
			if category == "thought_level" || reasoningIDRe.MatchString(idLower) {
				effortOpt = sel
				continue
			}
			if category != "model" && category != "mode" {
				label := sel.Name
				if sel.Description != nil {
					label += " " + *sel.Description
				}
				if reasoningLabelRe.MatchString(label) {
					effortOpt = sel
				}
			}
		}
	}

	if modelOpt != nil {
		cat.ModelConfigID = string(modelOpt.Id)
		cat.DefaultModel = string(modelOpt.CurrentValue)
		cat.Models = flattenSelectOptions(modelOpt.Options)
	}
	if effortOpt != nil {
		cat.EffortConfigID = string(effortOpt.Id)
		cat.DefaultEffort = string(effortOpt.CurrentValue)
		cat.Efforts = flattenSelectOptions(effortOpt.Options)
	}
	return cat
}

func flattenSelectOptions(opts acpsdk.SessionConfigSelectOptions) []domain.ConfigChoice {
	var out []domain.ConfigChoice
	seen := make(map[string]struct{})
	add := func(o acpsdk.SessionConfigSelectOption) {
		id := string(o.Value)
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		c := domain.ConfigChoice{
			ID:   id,
			Name: o.Name,
		}
		if c.Name == "" {
			c.Name = id
		}
		if o.Description != nil {
			c.Description = *o.Description
		}
		out = append(out, c)
	}

	if opts.Ungrouped != nil {
		for _, o := range *opts.Ungrouped {
			add(o)
		}
	}
	if opts.Grouped != nil {
		for _, g := range *opts.Grouped {
			for _, o := range g.Options {
				add(o)
			}
		}
	}
	return out
}

// ApplyModelAndEffort applies requested model and/or reasoning effort via ACP session/set_config_option.
// Returns the latest extracted ProviderCatalog (updated if the agent returns fresh configOptions).
func ApplyModelAndEffort(
	ctx context.Context,
	conn *acpsdk.ClientSideConnection,
	acpSessionID string,
	initialOptions []acpsdk.SessionConfigOption,
	model string,
	effort string,
) domain.ProviderCatalog {
	opts := initialOptions
	cat := ExtractCatalog(opts)

	if model != "" {
		cfgID := cat.ModelConfigID
		if cfgID == "" {
			cfgID = "model"
		}
		if resp, err := conn.SetSessionConfigOption(ctx, acpsdk.SetSessionConfigOptionRequest{
			ValueId: &acpsdk.SetSessionConfigOptionValueId{
				SessionId: acpsdk.SessionId(acpSessionID),
				ConfigId:  acpsdk.SessionConfigId(cfgID),
				Value:     acpsdk.SessionConfigValueId(model),
			},
		}); err == nil && len(resp.ConfigOptions) > 0 {
			opts = resp.ConfigOptions
			cat = ExtractCatalog(opts)
		}
	}

	if effort != "" {
		cfgID := cat.EffortConfigID
		if cfgID == "" {
			cfgID = "reasoning_effort"
		}
		if resp, err := conn.SetSessionConfigOption(ctx, acpsdk.SetSessionConfigOptionRequest{
			ValueId: &acpsdk.SetSessionConfigOptionValueId{
				SessionId: acpsdk.SessionId(acpSessionID),
				ConfigId:  acpsdk.SessionConfigId(cfgID),
				Value:     acpsdk.SessionConfigValueId(effort),
			},
		}); err == nil && len(resp.ConfigOptions) > 0 {
			cat = ExtractCatalog(resp.ConfigOptions)
		}
	}

	return cat
}
