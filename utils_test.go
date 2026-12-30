package sqlgo

import "testing"

func TestDeepCopyMap(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		if deepCopyMap(nil) != nil {
			t.Error("nil should stay nil")
		}
	})

	t.Run("nested values are independent", func(t *testing.T) {
		src := map[string]any{
			"a": 1,
			"m": map[string]any{"k": "v"},
			"s": []any{1, "x"},
		}

		dst := deepCopyMap(src)
		dst["a"] = 9
		dst["m"].(map[string]any)["k"] = "changed"
		dst["s"].([]any)[0] = 99

		if src["a"] != 1 {
			t.Errorf("top-level value leaked: %v", src["a"])
		}

		if src["m"].(map[string]any)["k"] != "v" {
			t.Errorf("nested map leaked: %v", src["m"])
		}

		if src["s"].([]any)[0] != 1 {
			t.Errorf("nested slice leaked: %v", src["s"])
		}
	})
}

func TestMergeMap(t *testing.T) {
	t.Run("nil base creates a new map", func(t *testing.T) {
		got := mergeMap(nil, map[string]any{"a": 1})
		if got == nil || got["a"] != 1 {
			t.Errorf("got %v, want map[a:1]", got)
		}
	})

	t.Run("nil overlay keeps base", func(t *testing.T) {
		got := mergeMap(map[string]any{"a": 1}, nil)
		if got["a"] != 1 {
			t.Errorf("got %v, want map[a:1]", got)
		}
	})

	t.Run("overlay wins", func(t *testing.T) {
		base := map[string]any{"a": 1, "b": 2}
		got := mergeMap(base, map[string]any{"b": 3})

		if got["b"] != 3 {
			t.Errorf("b = %v, want 3", got["b"])
		}

		if got["a"] != 1 {
			t.Errorf("a = %v, want 1", got["a"])
		}
	})
}

func TestIif(t *testing.T) {
	cases := []struct {
		aStr, bStr, want string
	}{
		{"alias", "sqlId", "alias"},
		{"", "sqlId", "sqlId"},
		{"   ", "sqlId", "   "}, //空白串不算空
		{"", "", ""},
	}

	for _, c := range cases {
		if got := iif(c.aStr, c.bStr); got != c.want {
			t.Errorf("iif(%q, %q) = %q, want %q", c.aStr, c.bStr, got, c.want)
		}
	}
}

func TestIifx(t *testing.T) {
	if got := iifx("def"); got != "def" {
		t.Errorf("iifx(\"def\") = %q, want def", got)
	}

	if got := iifx("def", "", "alias"); got != "alias" {
		t.Errorf("iifx = %q, want alias", got)
	}

	if got := iifx("def", "", ""); got != "def" {
		t.Errorf("iifx = %q, want def", got)
	}

	if got := iifx("def", "first", "second"); got != "first" {
		t.Errorf("iifx = %q, want first", got)
	}
}
