package work

import (
	"fmt"
	"math"
)

// Evaluate evaluates a Condition against current variable values.
// A nil Condition is true; a present Condition must have a nonempty
// list. vars carries the declared variable types (needed to parse the
// predicate operands); values carries the current values as canonical
// Go values (bool, int64, float64 or string, as produced by
// TypedValue and DefaultValues).
//
// Evaluation is strict: a predicate on an undeclared variable, a
// missing value or a value of the wrong type is an error, not false.
// Equality is type-aware and never coerces strings or booleans.
// Integer and number operands compare numerically; integers inside
// the safe range compare exactly. For an integer variable the
// current value must be an int64 inside the safe integer range:
// a float64 current or an out-of-range int64 is invalid canonical
// state and is rejected, not compared.
func Evaluate(cond *Condition, vars map[string]Variable, values map[string]any) (bool, error) {
	if cond == nil {
		return true, nil
	}
	if len(cond.All) == 0 {
		return false, fmt.Errorf("condition must not be empty")
	}
	for i, p := range cond.All {
		ok, err := evalPredicate(p, vars, values)
		if err != nil {
			return false, fmt.Errorf("predicate %d: %w", i, err)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func evalPredicate(p Predicate, vars map[string]Variable, values map[string]any) (bool, error) {
	vv, ok := vars[p.Variable]
	if !ok {
		return false, fmt.Errorf("variable %q is not declared", p.Variable)
	}
	current, ok := values[p.Variable]
	if !ok {
		return false, fmt.Errorf("no current value for variable %q", p.Variable)
	}
	want, err := TypedValue(p.Equals, vv.Type)
	if err != nil {
		return false, fmt.Errorf("invalid equals value: %v", err)
	}
	equal, err := typedEqual(current, want, vv.Type)
	if err != nil {
		return false, fmt.Errorf("current value for variable %q: %v", p.Variable, err)
	}
	return equal, nil
}

// typedEqual compares a current value with a wanted value under a
// declared type. Numeric values compare as float64; integers inside
// the safe range are exactly representable, so the comparison is
// exact. Integer currents must be int64 inside the safe range;
// float64 currents and out-of-range int64 values are invalid
// canonical state. Number currents accept int64 or float64.
func typedEqual(current, want any, typ VarType) (bool, error) {
	switch typ {
	case VarBoolean:
		c, ok := current.(bool)
		if !ok {
			return false, fmt.Errorf("value is %T, want boolean", current)
		}
		w, ok := want.(bool)
		if !ok {
			return false, fmt.Errorf("operand is %T, want boolean", want)
		}
		return c == w, nil
	case VarString:
		c, ok := current.(string)
		if !ok {
			return false, fmt.Errorf("value is %T, want string", current)
		}
		w, ok := want.(string)
		if !ok {
			return false, fmt.Errorf("operand is %T, want string", want)
		}
		return c == w, nil
	case VarInteger:
		c, ok := current.(int64)
		if !ok {
			return false, fmt.Errorf("value is %T, want an integer", current)
		}
		if c > MaxSafeInteger || c < -MaxSafeInteger {
			return false, fmt.Errorf("integer value %d is outside the safe integer range", c)
		}
		w, ok := want.(int64)
		if !ok {
			return false, fmt.Errorf("operand is %T, want an integer", want)
		}
		return c == w, nil
	case VarNumber:
		c, err := toFloat(current)
		if err != nil {
			return false, fmt.Errorf("value is %T, want a number", current)
		}
		w, err := toFloat(want)
		if err != nil {
			return false, fmt.Errorf("operand is %T, want a number", want)
		}
		return c == w, nil
	default:
		return false, fmt.Errorf("unknown variable type %q", string(typ))
	}
}

// toFloat converts an int64 or float64 to float64. It rejects
// non-finite values.
func toFloat(v any) (float64, error) {
	switch n := v.(type) {
	case int64:
		return float64(n), nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, fmt.Errorf("number is not finite")
		}
		return n, nil
	default:
		return 0, fmt.Errorf("not a number")
	}
}
