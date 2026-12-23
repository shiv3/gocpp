# NATS MessageRouter

`github.com/shiv3/gocpp/addons/router-nats` implements
`storage.MessageRouter` using NATS request/reply.

```go
nc, err := nats.Connect(nats.DefaultURL)
if err != nil {
	return err
}

router := routernats.New(nc, "csms-a", registry)
server := csms.NewServer(
	csms.WithInstanceID("csms-a"),
	csms.WithConnectionRegistry(registry),
	csms.WithMessageRouter(router),
)
```

Each instance serves remote calls on `gocpp.route.<instanceID>` by default.
`CallRemote` resolves the charge point owner with
`ConnectionRegistry.LookupGlobal`, sends a request to the target instance
subject, and returns the remote handler response.

Use `WithSubjectPrefix` when several deployments share the same NATS account:

```go
router := routernats.New(nc, "csms-a", registry, routernats.WithSubjectPrefix("prod.gocpp.route"))
```

NATS delivers the messages of a subscription one after another; `ServeRemote`
runs each request in its own goroutine, so a charge point that is slow to answer
does not hold up the calls for other charge points. `WithMaxConcurrentRequests`
bounds how many run at once (default 256); at the bound, delivery waits.
`ServeRemote` returns after the requests in flight have finished.

## Integration Test

Default tests use a fake transport and do not open sockets. To run the live
NATS test:

```sh
nats-server -p 4222
NATS_URL=nats://127.0.0.1:4222 go test -tags=integration ./...
```
