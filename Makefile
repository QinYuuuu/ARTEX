.PHONY: test graph

test:
	go test $(TEST_FLAGS) ./...

graph:
	module=$$(go list -m) && \
		go run github.com/ofabry/go-callvis@v0.7.1 -algo rta -nostd \
		-group pkg,type -limit "$$module" $(if $(FOCUS),-focus "$$module/$(FOCUS)") \
		-skipbrowser -http 127.0.0.1:7878 ./cmd/artex
