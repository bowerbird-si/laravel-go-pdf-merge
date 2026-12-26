//go:build !race

package pdfmerge

// raceDetectorOn says that the tests run under the race detector, which makes code that
// allocates a good deal slower.
const raceDetectorOn = false
