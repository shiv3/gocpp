.PHONY: schemas-fetch codegen changelog-21 test test-race fuzz lint tidy interop

schemas-fetch:
	./scripts/fetch-schemas.sh

changelog-21:
	go run ./internal/codegen/cmd/diff -from v201 -to v21

codegen:
	go run ./internal/codegen -version v16
	go run ./internal/codegen -version v201
	go run ./internal/codegen -version v21

test:
	go test ./...

test-race:
	go test -race ./...

# Run every fuzz target briefly (FUZZTIME per target, default 20s).
FUZZTIME ?= 20s
fuzz:
	go test -run '^$$' -fuzz '^FuzzParseEquivalence$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/ocppj
	go test -run '^$$' -fuzz '^FuzzParseRoundTrip$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/ocppj
	go test -run '^$$' -fuzz '^FuzzEncodeEquivalence$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/ocppj
	go test -run '^$$' -fuzz '^FuzzVerifyPayload$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/ocppj/signing
	go test -run '^$$' -fuzz '^FuzzLenientEquivalence$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/schema
	go test -run '^$$' -fuzz '^FuzzDecodeEquivalence$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/schema
	go test -run '^$$' -fuzz '^FuzzValidatorInvariants$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/schema
	go test -run '^$$' -fuzz '^FuzzTypedDecode$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/schema
	cd addons/link-grpc && go test -run '^$$' -fuzz '^FuzzLinkDecode$$' -fuzztime $(FUZZTIME) -parallel 2 ./linkconv
	go test -run '^$$' -fuzz '^FuzzConnInbound$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/dispatcher
	go test -run '^$$' -fuzz '^FuzzUnmarshalIntegral$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/codec
	go test -run '^$$' -fuzz '^FuzzScanCorruptPrefix$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/dispatcher
	go test -run '^$$' -fuzz '^FuzzPendingModel$$' -fuzztime $(FUZZTIME) -parallel 2 ./core/dispatcher
	go test -run '^$$' -fuzz '^FuzzIDTokenStatuses$$' -fuzztime $(FUZZTIME) -parallel 2 ./cmd/gocpp-csms/internal/config
	go test -run '^$$' -fuzz '^FuzzVersions$$' -fuzztime $(FUZZTIME) -parallel 2 ./cmd/gocpp-csms/internal/config

lint:
	golangci-lint run

tidy:
	go mod tidy

# Interoperability matrix against third-party OCPP implementations (docs/interop.md).
# Needs docker; pulls several GB. INTEROP_PEERS / INTEROP_VERSIONS narrow it.
interop:
	go test -tags interop -count=1 -timeout 60m -json -run 'TestInterop_Gocpp' ./interop/ > interop-results.json || true
	python3 scripts/interop-matrix.py interop-results.json --failures
