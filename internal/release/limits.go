package release

import "time"

type limits struct {
	redirects          int           // for one lookup or one file
	lookup, stage      time.Duration // for the whole call
	quiet              time.Duration // without a byte from GitHub during a download
	run                time.Duration // for the version check of the new program
	checksums, archive int64         // bytes as downloaded
	unpacked, program  int64         // bytes of everything in the archive, and of the program alone
}

// production is alone in this file for the same reason as transport in source.go.
var production = limits{
	redirects: 5,
	lookup:    15 * time.Second,
	stage:     5 * time.Minute,
	quiet:     30 * time.Second,
	run:       30 * time.Second,
	checksums: 1 << 20,
	archive:   64 << 20,
	unpacked:  128 << 20,
	program:   64 << 20,
}
