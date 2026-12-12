package accept

import (
	"math/big"
	"strings"
)

// decimalString formats a non-negative rational that is a terminating
// decimal. The rule matches outcome.MergedSessionCost: a denominator other
// than powers of two and five is not a terminating decimal, and a scale
// past 24 places is refused. The helpers are copied so this package does
// not change MergedSessionCost and does not import its unexported functions.
func decimalString(rat *big.Rat) (string, bool) {
	if rat.Sign() == 0 {
		return "0", true
	}
	neg := rat.Sign() < 0
	num := new(big.Int).Abs(rat.Num())
	den := new(big.Int).Set(rat.Denom())
	two := factor(den, 2)
	five := factor(den, 5)
	if den.Cmp(big.NewInt(1)) != 0 {
		return "", false
	}
	scale := two
	if five > scale {
		scale = five
	}
	if scale > 24 {
		return "", false
	}
	scaled := new(big.Int).Set(num)
	if scale > two {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(2), big.NewInt(int64(scale-two)), nil))
	}
	if scale > five {
		scaled.Mul(scaled, new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(scale-five)), nil))
	}
	digits := scaled.String()
	var text string
	if scale == 0 {
		text = digits
	} else if len(digits) <= scale {
		digits = strings.Repeat("0", scale-len(digits)+1) + digits
		point := len(digits) - scale
		text = digits[:point] + "." + strings.TrimRight(digits[point:], "0")
	} else {
		point := len(digits) - scale
		frac := strings.TrimRight(digits[point:], "0")
		text = digits[:point]
		if frac != "" {
			text += "." + frac
		}
	}
	if neg {
		return "-" + text, true
	}
	return text, true
}

func roundDecimal(rat *big.Rat, places int) string {
	return strings.TrimRight(strings.TrimRight(rat.FloatString(places), "0"), ".")
}

func factor(n *big.Int, p int64) int {
	base := big.NewInt(p)
	count := 0
	mod := new(big.Int)
	for {
		mod.Mod(n, base)
		if mod.Sign() != 0 {
			return count
		}
		n.Quo(n, base)
		count++
	}
}
