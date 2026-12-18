package plugin_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/abanna/herdr-agentisan/internal/plugin"
)

func TestReadInConfigDir(t *testing.T) {
	t.Parallel()
	const own = "herdr/plugins/config/nerdsrun.agentisan"
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"HOME": "/u"}, "/u/.config/" + own},
		{map[string]string{"HOME": "/u", "XDG_CONFIG_HOME": "/x"}, "/x/" + own},
		{map[string]string{"HOME": "/u", "XDG_CONFIG_HOME": ""}, own},
		{map[string]string{"HOME": "/u", "XDG_CONFIG_HOME": "rel"}, "rel/" + own},
		{map[string]string{"HOME": ""}, ".config/" + own},
		{map[string]string{"HOME": "\xff"}, ""},
		{map[string]string{"HOME": "/u", "XDG_CONFIG_HOME": "\xff"}, "/u/.config/" + own},
		{map[string]string{"HERDR_PLUGIN_CONFIG_DIR": "/explicit", "XDG_CONFIG_HOME": "/x"}, "/explicit"},
		{map[string]string{"HERDR_PLUGIN_CONFIG_DIR": "", "XDG_CONFIG_HOME": "/x//./y/.."}, "/x/" + own},
	} {
		assert.Equal(t, tc.want, plugin.ConfigDir(lookupFrom(tc.env)), tc.env)
	}
}
