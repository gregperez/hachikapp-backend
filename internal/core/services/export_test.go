package services

// Test hooks for the external services_test package.

// NewMemVaccines returns the in-memory vaccine store of the package tests.
func NewMemVaccines() *memVaccines { return newMemVaccines() }

// JPEGWithComment builds a small JPEG carrying a metadata comment.
var JPEGWithComment = jpegWithComment

// NewMemConsultations returns the in-memory consultation and history store of the package tests.
func NewMemConsultations() *memConsultations { return newMemConsultations() }
