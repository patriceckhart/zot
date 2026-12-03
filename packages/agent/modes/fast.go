package modes

import (
	"strings"

	"github.com/patriceckhart/zot/packages/provider"
)

func (i *Interactive) openFastPicker(tier provider.ServiceTier) {
	item := settingsItem{
		key:   "service_tier",
		label: "Responses service tier",
		desc:  "Faster tiers may cost more. Availability depends on the provider, model, and account.",
		options: []settingsOption{
			{value: "off", label: "Off", desc: "use the provider default"},
			{value: "on", label: "Fast", desc: "request priority"},
			{value: "ultrafast", label: "Ultrafast", desc: "request ultrafast"},
		},
	}
	switch tier {
	case provider.ServiceTierPriority:
		item.choice = 1
	case provider.ServiceTierUltrafast:
		item.choice = 2
	}
	i.settingsDialog.OpenDirectOption(item)
}

func (i *Interactive) runFastCommand(args []string) {
	if i.rejectAttachedAction("/fast", "use a local interactive session") {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.statusOK = ""
	i.statusErr = ""
	if i.agent == nil || !provider.SupportsFastMode(i.cfg.Provider, i.cfg.Model) {
		i.statusErr = "fast mode is unavailable for the selected provider and model"
		return
	}
	var tier provider.ServiceTier
	switch len(args) {
	case 0:
		i.openFastPicker(i.agent.ServiceTier())
		return
	case 1:
		switch strings.ToLower(args[0]) {
		case "on", "fast":
			tier = provider.ServiceTierPriority
		case "ultrafast":
			tier = provider.ServiceTierUltrafast
		case "off":
			tier = provider.ServiceTierAuto
		default:
			i.statusErr = "usage: /fast [on|off|ultrafast]"
			return
		}
	default:
		i.statusErr = "usage: /fast [on|off|ultrafast]"
		return
	}
	i.agent.SetServiceTier(tier)
	switch tier {
	case provider.ServiceTierPriority:
		i.statusOK = "fast mode on (priority requested)"
	case provider.ServiceTierUltrafast:
		i.statusOK = "ultrafast requested"
	default:
		i.statusOK = "fast mode off"
	}
}
