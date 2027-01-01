package runtime

import "testing"

func TestStringGsubStringReplacement(t *testing.T) {
	e := libStdEnv(t)
	for _, tc := range []struct {
		subject, pattern, replacement, want string
		count                               float64
	}{
		{"a1 a2", "(%w+)", "word", "word word", 2},
		{"ab", "%a", "%0-%1-%%", "a-a-%b-b-%", 2},
		{"ab cd", "()(%w+)", "%1:%2", "1:ab 4:cd", 2},
		{"ab", "%d", "%", "ab", 0},
	} {
		r := libStdCallN(t, e, "string", "gsub", String(tc.subject), String(tc.pattern), String(tc.replacement))
		libStdStr(t, Pick(r, 0), tc.want)
		libStdNum(t, Pick(r, 1), tc.count)
	}
	libStdErr(t, "invalid capture index %2", func() {
		libStdCall(t, e, "string", "gsub", String("ab"), String("%a"), String("%2"))
	})
}
