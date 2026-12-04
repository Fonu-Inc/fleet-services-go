package domain

import "errors"

var ErrJobNotFound = errors.New("job not found")

// ErrJobChanged means the job was saved by someone else after it was read.
var ErrJobChanged = errors.New("this job was changed in the meantime; reload it and try again")
