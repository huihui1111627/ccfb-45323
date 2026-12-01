.PHONY: build test vet demo selftest verify web clean

build:
	go build ./...

test:
	go test -count=1 ./...

vet:
	go vet ./...

# 生成网页演示仓库（data/demo）
demo:
	go run ./cmd/genrepo --out data/demo

# 启动网页（默认 :8080，可用 ADDR=:18099 make web）
web:
	ADDR=$(ADDR) ./scripts/run_web.sh

# 完整大规模自测 + 独立核对（data/selftest）
selftest:
	./scripts/selftest.sh

# 只跑独立检查器（需先跑过 selftest）
verify:
	python3 -I tools/verify.py --dir data/selftest

clean:
	rm -rf bin data/smoke
