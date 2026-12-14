package domain

import "errors"

var (
	ErrJobNotFound                 = errors.New("job not found")
	ErrJobChanged                  = errors.New("this job was changed in the meantime; reload it and try again")
	ErrDriverStatusRequestNotFound = errors.New("driver status request not found")
)
