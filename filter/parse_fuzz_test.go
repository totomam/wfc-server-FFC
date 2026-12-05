package filter

import "testing"

// FuzzParse: Parse (and Eval on whatever it accepts) must return an error for bad input, never panic. A non-string
// panic used to re-panic out of Parse's recover (errors.New(str.(string))).
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"",
		"dwc_mver = 90 and dwc_pid != 1000000001 and maxplayers = 2 and numplayers < 2 and dwc_mtype = 0 and dwc_hoststate = 2",
		"dwc_pid = 603729309",
		"(a = 1 or b = 'x') and c like 'y%'",
		"maxplayers > foo",
		"a << -1",
		"((((",
		"'unterminated",
		"a = 1 and",
	} {
		f.Add(s)
	}
	ctx := map[string]string{"dwc_mver": "90", "dwc_pid": "1", "maxplayers": "2", "numplayers": "1", "a": "1", "b": "x", "c": "y"}
	f.Fuzz(func(t *testing.T, s string) {
		tree, err := Parse(s)
		if err != nil || tree == nil {
			return
		}
		_, _ = Eval(tree, ctx, "dental2ds")
	})
}
