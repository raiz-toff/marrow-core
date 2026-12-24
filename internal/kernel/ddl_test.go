package kernel

import (
	"strings"
	"testing"
)

func TestBuildIdentifier_CollisionsAndLengthCap(t *testing.T) {
	t.Run("cross_pack_same_kind_distinct", func(t *testing.T) {
		a := BuildIdentifier("kind_", "net.core\x00Device", "net.core_device", "_e1_spec")
		b := BuildIdentifier("kind_", "compute.core\x00Device", "compute.core_device", "_e1_spec")
		if a == b {
			t.Fatalf("expected distinct table names for different packs, both got %q", a)
		}
		if len(a) > 63 || len(b) > 63 {
			t.Fatalf("identifier exceeded 63 bytes: len(a)=%d len(b)=%d", len(a), len(b))
		}
	})

	t.Run("dot_underscore_and_pascal_fold_distinct", func(t *testing.T) {
		a := BuildIdentifier("kind_", "org.a\x00BDevice", "org.a_b_device", "_e1_spec")
		b := BuildIdentifier("kind_", "org.a.b\x00Device", "org.a.b_device", "_e1_spec")
		c := BuildIdentifier("kind_", "org.a_b\x00Device", "org.a_b_device", "_e1_spec")
		if a == b || a == c || b == c {
			t.Fatalf("expected distinct identifiers, got a=%q b=%q c=%q", a, b, c)
		}

		vrfUpper := BuildIdentifier("kind_", "net.core\x00VRF", "net.core_vrf", "_e1_spec")
		vrfMixed := BuildIdentifier("kind_", "net.core\x00Vrf", "net.core_vrf", "_e1_spec")
		if vrfUpper == vrfMixed {
			t.Fatalf("expected distinct identifiers for VRF vs Vrf, both got %q", vrfUpper)
		}
	})

	t.Run("over_63_bytes_truncated_with_hash_distinct", func(t *testing.T) {
		longPrefix := strings.Repeat("a", 72)
		bodyA := "org.long." + longPrefix + "_alpha"
		bodyB := "org.long." + longPrefix + "_beta"
		idA := BuildIdentifier("kind_", "org.long\x00"+longPrefix+"Alpha", bodyA, "_e1_spec")
		idB := BuildIdentifier("kind_", "org.long\x00"+longPrefix+"Beta", bodyB, "_e1_spec")
		if idA == idB {
			t.Fatalf("long identifiers collided: %q", idA)
		}
		if len(idA) > 63 || len(idB) > 63 {
			t.Fatalf("identifier exceeded 63 bytes: len(idA)=%d len(idB)=%d", len(idA), len(idB))
		}
		if idA != BuildIdentifier("kind_", "org.long\x00"+longPrefix+"Alpha", bodyA, "_e1_spec") {
			t.Fatalf("BuildIdentifier is not deterministic")
		}
	})

	t.Run("huge_prefix_and_suffix_falls_back_to_hash", func(t *testing.T) {
		got := BuildIdentifier(strings.Repeat("p", 40), "net.core\x00Device", "body", strings.Repeat("s", 40))
		if len(got) != 63 {
			t.Fatalf("expected 63-byte fallback hash, got len=%d (%q)", len(got), got)
		}
	})
}

func TestQuoteIdentifier(t *testing.T) {
	if _, err := QuoteIdentifier(""); err == nil {
		t.Fatal("expected error for empty identifier")
	}
	if _, err := QuoteIdentifier(strings.Repeat("x", 64)); err == nil {
		t.Fatal("expected error for 64-byte identifier")
	}
	if _, err := QuoteIdentifier("bad\x00id"); err == nil {
		t.Fatal("expected error for NUL byte")
	}
	q, err := QuoteIdentifier(`weird"name`)
	if err != nil {
		t.Fatal(err)
	}
	if q != `"weird""name"` {
		t.Fatalf("unexpected sanitized identifier: %q", q)
	}
}
