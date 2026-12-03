package main

// fixed is an api.Config function that always answers v.
func fixed[T any](v T) func() T { return func() T { return v } }
