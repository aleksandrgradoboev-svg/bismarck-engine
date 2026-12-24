package jsonschema

import "sync"

// Options are what a schema compiles with.
type Options struct {
	// Draft7 applies draft 7's semantics; the default is draft 2020-12.
	Draft7 bool
	// Formats are the format names to check; format is an annotation for any
	// other name.
	Formats map[string]func(string) bool
	// Schemas are documents by URI, for references to other documents.
	Schemas map[string]any
	// RejectUnresolved compiles a $ref that names nothing as false, so only
	// values at that place fail; by default the schema does not compile.
	RejectUnresolved bool
}

// Validator is a compiled schema. It is safe for concurrent use: calls run one
// at a time.
type Validator struct {
	mu   sync.Mutex
	c    *compiler
	root check
}

// Compile compiles a schema. It fails when the schema is malformed.
func Compile(schema any, options Options) (*Validator, error) {
	for _, dynamic := range []bool{false, true} {
		v := &Validator{c: newCompiler(schema, options, dynamic)}
		err := v.run(func() { v.root = v.c.check(schema, rootBase) })
		if err == nil {
			return v, nil
		}
		// Most schemas compile without tracking the dynamic scope.
		if err != errRestart {
			return nil, err
		}
	}
	return nil, errRestart // unreachable: a dynamic compile never restarts
}

// run runs one operation of the validator, turning a failure into its error.
func (v *Validator) run(operation func()) (err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.c.depth, v.c.scope = 0, v.c.scope[:0]
	defer func() {
		if r := recover(); r != nil {
			f, ok := r.(failure)
			if !ok {
				panic(r)
			}
			err = f.err
		}
	}()
	operation()
	return nil
}

// Check reports whether value is valid. An error means the schema could not
// decide: it refers to itself without end.
func (v *Validator) Check(value any) (ok bool, err error) {
	err = v.run(func() { ok = v.root(value) })
	return ok, err
}

// Errors are why value is invalid, one per failing keyword; none when it is
// valid.
func (v *Validator) Errors(value any) (errs []Error, err error) {
	err = v.run(func() {
		if !v.root(value) {
			errs = v.c.explain(value)
		}
	})
	return errs, err
}

// Coerce is value coerced towards the schema, value itself when nothing
// changes. Only the changed paths are copied.
func (v *Validator) Coerce(value any) (coerced any, err error) {
	err = v.run(func() { coerced = v.c.coerce(value) })
	return coerced, err
}

// Parse coerces value, then checks it: the coerced value, and its errors when
// it is not valid.
func (v *Validator) Parse(value any) (coerced any, errs []Error, err error) {
	if coerced, err = v.Coerce(value); err != nil {
		return nil, nil, err
	}
	errs, err = v.Errors(coerced)
	return coerced, errs, err
}
