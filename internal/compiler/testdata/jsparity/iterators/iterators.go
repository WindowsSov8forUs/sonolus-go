// Package iterators has the iterator functions the loops of jsparity use from another package.
package iterators

// Upto yields 1 to n.
func Upto(n float64) func(yield func(float64) bool) {
	return func(yield func(float64) bool) {
		for i := 1.0; i <= n; i++ {
			if !yield(i) {
				return
			}
		}
	}
}
