package semver

import "testing"

func TestParseAndCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.1.0", "1.0.9", 1},
		{"2.0.0", "1.9.9", 1},
		{"v1.2.3", "1.2.3", 0},
		{"1.0.0-rc.1", "1.0.0", -1},  // 预发布低于正式版
		{"1.0.0-rc.2", "1.0.0-rc.1", 1},
		{"1.0.0-1", "1.0.0-alpha", -1}, // SemVer：数字标识符优先级低于字符串
	}
	for _, c := range cases {
		va, err := Parse(c.a)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.a, err)
		}
		vb, err := Parse(c.b)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.b, err)
		}
		if got := va.Compare(vb); got != c.want {
			t.Errorf("Compare(%s,%s)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestRangeMatch(t *testing.T) {
	cases := []struct {
		rng string
		ver string
		want bool
	}{
		{"*", "9.9.9", true},
		{"*", "0.0.1", true},
		{"1.*", "1.9.9", true},
		{"1.*", "2.0.0", false},
		{"1.2.*", "1.2.9", true},
		{"1.2.*", "1.3.0", false},
		{"=1.2.3", "1.2.3", true},
		{"=1.2.3", "1.2.4", false},
		{"!=1.2.3", "1.2.3", false},
		{">=1.0.0,<2.0.0", "1.9.9", true},
		{">=1.0.0,<2.0.0", "2.0.0", false},
		{">=1.0.0,<2.0.0", "0.9.9", false},
		{"^1.2.3", "1.9.9", true},
		{"^1.2.3", "2.0.0", false},
		{"^1.2.3", "1.2.2", false},
		{"^0.2.3", "0.2.9", true},
		{"^0.2.3", "0.3.0", false},
		{"^0.0.3", "0.0.3", true},
		{"^0.0.3", "0.0.4", false},
		{"~1.2.3", "1.2.9", true},
		{"~1.2.3", "1.3.0", false},
		{"~1.2.3", "1.2.2", false},
		{">=1.0.0,<2.0.0 || >=3.0.0", "2.5.0", false},
		{">=1.0.0,<2.0.0 || >=3.0.0", "3.1.0", true},
		{">=1.0.0 || >=3.0.0", "0.9.0", false},
		{"1.2.3", "1.2.3", true}, // 裸版本 = 精确
	}
	for _, c := range cases {
		r, err := ParseRange(c.rng)
		if err != nil {
			t.Fatalf("ParseRange(%q): %v", c.rng, err)
		}
		v, err := Parse(c.ver)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.ver, err)
		}
		if got := r.Match(v); got != c.want {
			t.Errorf("Range %q Match %s = %v want %v", c.rng, c.ver, got, c.want)
		}
	}
}

func TestParseRangeErrors(t *testing.T) {
	for _, bad := range []string{"", ">= ", "1.2.3.4", ">=foo"} {
		if _, err := ParseRange(bad); err == nil {
			t.Errorf("期望解析失败: %q", bad)
		}
	}
}
