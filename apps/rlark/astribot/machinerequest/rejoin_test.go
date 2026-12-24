package machinerequest

import "testing"

func TestARobotRejoinsOnlyAsItsClassesModel(t *testing.T) {
	for _, test := range []struct{ admitted, requested, class, code string }{
		{"s1u", "", "s1u", ""},
		{"", "", "s1u", ""},
		{"legacy-s1u", "s1u", "s1u", ""},
		{"legacy-s1u", "", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"s1u", "other", "s1u", "ROBOT_MODEL_MISMATCH"},
		{"", "other", "s1u", "ROBOT_MODEL_REQUIRED"},
		{"s1u", "s1u", "", "ROBOT_MODEL_REQUIRED"},
	} {
		code := ""
		if refused := rejoinModelRefusal(test.admitted, test.requested, test.class); refused != nil {
			code = refused.Code
		}
		if code != test.code {
			t.Errorf("%+v: %q", test, code)
		}
	}
}
