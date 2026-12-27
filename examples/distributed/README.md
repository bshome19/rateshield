# See Redis failover for yourself

Two servers share a limit of 20 requests per 10 seconds through Redis. When you stop Redis, each allows half of it from memory, so together they still allow 20. Logins, which have their own limit of 5, are blocked instead.

You need Go and Docker. From this directory, start Redis:

```bash
docker compose up -d --wait
```

Start the two servers, each in its own terminal:

```bash
PORT=8081 go run .
```

```bash
PORT=8082 go run .
```

## 1. Redis is running

Send 40 requests, alternating between the servers:

```bash
for i in $(seq 20); do curl -s -o /dev/null -w '%{http_code} limit=%header{x-ratelimit-limit}\n' "http://localhost:{8081,8082}/"; done | sort | uniq -c
```

```text
  20 200 limit=20
  20 429 limit=20
```

## 2. Redis goes down

```bash
docker compose stop redis
```

Send the 40 requests again. Each server now allows 10:

```text
  20 200 limit=10
  20 429 limit=10
```

After 5 failed tries, each server logs `Redis is down: limiting from memory, blocking logins` and stops waiting for Redis.

Now try the login page:

```bash
for i in $(seq 5); do curl -s -o /dev/null -w '%{http_code}\n' "http://localhost:{8081,8082}/login"; done | sort | uniq -c
```

```text
  10 503
```

Counting logins on each server would weaken a limit that protects passwords, so `/login` uses `PrimaryOnly` and `FailClosed` in [main.go](main.go).

## 3. Redis comes back

```bash
docker compose start redis
```

Wait 20 seconds, so the earlier requests no longer count, and send the 40 requests again. The servers share one limit again:

```text
  20 200 limit=20
  20 429 limit=20
```

The first requests test Redis. After two successes, each server logs `Redis is back: sharing limits again`.

## A Redis that hangs

`docker compose pause redis` makes Redis stop answering without closing its connections, which is harder to detect. Each server's first 5 requests take about 0.2 seconds, the timeout set in [main.go](main.go), and the rest are fast. Undo it with `docker compose unpause redis`.

## Clean up

Stop the servers with Ctrl+C, then:

```bash
docker compose down
```

To use another Redis, set `REDIS_ADDR`, for example `REDIS_ADDR=redis.internal:6379`.
