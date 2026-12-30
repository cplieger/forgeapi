package seam

// NameOf is v's of names, and the first of them for a value outside them.
func NameOf[T ~int](names []string, v T) string {
	if v < 0 || int(v) >= len(names) {
		return names[0]
	}
	return names[v]
}
