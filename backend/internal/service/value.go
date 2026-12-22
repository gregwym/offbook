package service

// value returns what v points at, or the zero value.
func value[T any](v *T) (zero T) {
	if v != nil {
		return *v
	}
	return zero
}
