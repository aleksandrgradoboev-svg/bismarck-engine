package jsonschema

import (
	"strings"
	"testing"
	"time"
)

func compileText(t *testing.T, schema string) *Validator {
	t.Helper()
	v, err := Compile(decode(t, schema), Options{RejectUnresolved: true})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Parse converts through recursive unions, and never changes its input.
func TestParseRecursiveUnion(t *testing.T) {
	v := compileText(t, `{"anyOf":[{"type":"number"},{"type":"array","items":{"$ref":"#"}}]}`)
	for _, c := range [][2]string{{`"42"`, `42`}, {`[1,"2",["3"]]`, `[1,2,[3]]`}, {`{}`, ``}} {
		input := decode(t, c[0])
		got, errs, err := v.Parse(input)
		if err != nil {
			t.Fatal(err)
		}
		if (len(errs) == 0) != (c[1] != "") || (c[1] != "" && stringify(got) != c[1]) {
			t.Errorf("%s: got %s, errors %v; want %s", c[0], stringify(got), errs, c[1])
		}
		if stringify(input) != c[0] {
			t.Errorf("%s: the input became %s", c[0], stringify(input))
		}
	}
}

// A deep value every branch rejects takes linear time, not 2^depth.
func TestDeepRejectionIsLinear(t *testing.T) {
	v := compileText(t, `{"type":"object","properties":{"s":{"$ref":"#/$defs/S"}},"$defs":{"S":{"anyOf":[
		{"type":"object","additionalProperties":{"$ref":"#/$defs/S"},"required":["a"]},
		{"type":"object","additionalProperties":{"$ref":"#/$defs/S"},"required":["b"]}]}}}`)
	value := decode(t, `{"s":`+strings.Repeat(`{"c":`, 40)+`{"x":1}`+strings.Repeat(`}`, 41))
	done := make(chan []Error, 1)
	go func() {
		_, errs, _ := v.Parse(value)
		done <- errs
	}()
	select {
	case errs := <-done:
		if len(errs) != 42 {
			t.Fatalf("%d errors, want 42", len(errs))
		}
		if last := errs[41]; last.Path != "/s"+strings.Repeat("/c", 40)+"/x" || last.Message != "expected object, got integer" {
			t.Fatalf("last error %+v", last)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("not linear")
	}
}

// A reference to itself, or a value nested without end, is an error and not a
// stack overflow, which would end the process.
func TestEndlessReferenceIsAnError(t *testing.T) {
	v := compileText(t, `{"$ref":"#"}`)
	if _, _, err := v.Parse(decode(t, `1`)); err == nil {
		t.Error("a schema that is only a reference to itself passed")
	}
	deep := any(1.0)
	for range 200_000 {
		deep = &Array{Items: []any{deep}}
	}
	v = compileText(t, `{"items":{"$ref":"#"}}`)
	if _, _, err := v.Parse(deep); err == nil {
		t.Error("a value 200,000 arrays deep passed")
	}
	v = compileText(t, `{"enum":[1],"uniqueItems":true}`)
	_, _, _ = v.Parse(deep)
	if _, err := Compile(deep, Options{}); err == nil {
		t.Error("an array compiled as a schema")
	}
}

// A pattern that backtracks without end is not enforced.
func TestRunawayPatternIsNotEnforced(t *testing.T) {
	p := compilePattern(`^(?=(a+)+$)(a+)+$`)
	start := time.Now()
	hit, enforced := p.match(strings.Repeat("a", 60) + "b")
	if hit || enforced {
		t.Errorf("hit %v, enforced %v", hit, enforced)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v", took)
	}
	if !p.passes(strings.Repeat("a", 60) + "b") {
		t.Error("the value was rejected")
	}
}

func TestUnresolvedReference(t *testing.T) {
	schema := `{"type":"object","properties":{"t":{"$ref":"#/definitions/Missing"}}}`
	v := compileText(t, schema)
	if ok, err := v.Check(decode(t, `{}`)); !ok || err != nil {
		t.Errorf("{} = %v, %v", ok, err)
	}
	if ok, _ := v.Check(decode(t, `{"t":1}`)); ok {
		t.Error("a value at the reference passed")
	}
	strict, err := Compile(decode(t, schema), Options{})
	if err == nil {
		_, err = strict.Check(decode(t, `{"t":1}`))
	}
	if err == nil {
		t.Error("no error without RejectUnresolved")
	}
}
