module github.com/segmentrouting/dsdn

go 1.27.5

require github.com/segmentrouting/dsdn/api v0.0.0

// The api module is developed in this repository; consume it from ./api.
replace github.com/segmentrouting/dsdn/api => ./api
