module github.com/bshome19/rateshield/e2e

go 1.26.0

require (
	github.com/alicebob/miniredis/v2 v2.38.0
	github.com/bshome19/rateshield v0.6.0
	github.com/bshome19/rateshield/store/redis v0.0.0
	github.com/redis/go-redis/v9 v9.24.1
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/yuin/gopher-lua v1.1.1 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace (
	github.com/bshome19/rateshield => ..
	github.com/bshome19/rateshield/store/redis => ../store/redis
)
