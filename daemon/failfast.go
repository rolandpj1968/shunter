package daemon

// FailsFast reports whether any of the failed jobs is a FAST job: one that
// matches a glob of fast. A job matched by none is SLOW (Roland, 23 Dec).
func FailsFast(fast, jobs []string) bool {
	for _, j := range jobs {
		for _, g := range fast {
			if Glob(g, j) {
				return true
			}
		}
	}
	return false
}

// Glob reports whether name matches pattern, in which * is any run of
// characters, "/" too, and ? is any one character. Every other character
// stands for itself: a matrix job's "checks (*)" is a literal "checks ("
// and ")" around anything, and a reusable workflow's "ci / *" crosses its
// slash.
func Glob(pattern, name string) bool {
	p, n := []rune(pattern), []rune(name)
	// The last star seen, and the place in name it was tried from.
	star, from := -1, 0
	i, j := 0, 0
	for j < len(n) {
		switch {
		case i < len(p) && (p[i] == '?' || p[i] == n[j]) && p[i] != '*':
			i++
			j++
		case i < len(p) && p[i] == '*':
			star, from = i, j
			i++
		case star >= 0:
			from++
			i, j = star+1, from
		default:
			return false
		}
	}
	for i < len(p) && p[i] == '*' {
		i++
	}
	return i == len(p)
}
