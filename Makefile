kill:
	pkill -9 warpnet && pkill -9 main

echo-main:
	go run -tags echo cmd/node/member/echo-member.go --node.network testnet --node.seed echo --database.dir echo --node.port 4002

echo-android:
	go run -tags echo -ldflags="-checklinkname=0" cmd/node/member/echo-member.go --node.network testnet

run-main:
	go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2
	cd cmd/node/member && wails build -m -nosyncgomod -devtools -tags webkit2_41 && ./build/bin/warpnet --node.network testnet --node.port 4000

run-second:
	 cd cmd/node/member && wails build -m -nosyncgomod -devtools -tags webkit2_41 && ./build/bin/warpnet --node.network testnet --node.port 4002 --node.seed backendtest --database.dir backend1

relay-main:
	go run cmd/node/relay/main.go --node.network testnet --node.print-psk

LLAMA_TAGS = llama
LLAMA_CXXFLAGS = -w -Wno-format -Wno-delete-incomplete
# Apple ld and clang need these with the pinned llama-go: core/moderation/cgo_darwin.go
ifeq ($(shell uname -s),Darwin)
LLAMA_TAGS = llama,shared_lib
LLAMA_CXXFLAGS += -std=c++17
endif

run-moderator:
	CGO_CXXFLAGS="$(LLAMA_CXXFLAGS)" go run -mod=mod -tags=$(LLAMA_TAGS) cmd/node/moderator/main.go --node.network testnet --node.port 4002 --node.seed moderatorlocalhost 2>/dev/null

tests:
	CGO_ENABLED=0 go test -short -p 8 -v ./...

prune-testnet:
	rm -rf $(HOME)/.warpdata/testnet/*

check-heap:
	@go build -gcflags="-m" ./... 2> /tmp/warpnet-escape.log || true
	@LC_ALL=C awk -f .github/scripts/heap-escape-report.awk /tmp/warpnet-escape.log

update-deps:
	go get -v -u all && go mod vendor

setup-hooks:
	git config core.hooksPath .githooks

ssh-do:
	ssh root@207.154.221.44

snapcraft:
	sudo rm -rf parts/ stage/ prime/ overlay/ .craft/ *.snap
	sudo snapcraft pack --destructive-mode
	sudo snapcraft clean
	sudo rm -rf parts/ stage/ prime/ overlay/ .craft/

snap-status:
	snapcraft status warpnet

build-windows:
	cd cmd/node/member && wails build -clean -platform windows -tags webkit2_41 -m -nosyncgomod --node.network testnet && cd -

download-golang-armv6:
	wget -c https://go.dev/dl/go1.26.0.linux-armv6l.tar.gz
  
.PHONY: frontend
frontend:
	cd frontend && make rebuild && cd -

aar:
	cd warpdroid && make aar && cd -
	go mod tidy && go mod vendor

copy-gguf:
	scp Llama-Guard-3-1B-Q4_K_M.gguf root@207.154.221.44:/root/.warpdata/Llama-Guard-3-1B-Q4_K_M.gguf

tag:
	VER="0.8.155" && git fetch origin && git tag -a "v$VER" -m "Release version $VER" origin/main && git push origin "v$VER" && git push codeberg "v$VER"

warpdroid-version:
	@code=$$(awk -F. '{print ($$1*1000000 + $$2*10000 + $$3) * 10}' version); \
	old=$$(cat warpdroid/fdroid/versionCode); \
	if [ "$$code" -le "$$old" ]; then echo "versionCode $$old is already >= $$code"; exit 1; fi; \
	echo "$$code" > warpdroid/fdroid/versionCode; \
	git add warpdroid/fdroid/versionCode; \
	echo "warpdroid versionCode: $$old -> $$code"

ios-dev-mode:
	sudo ~/.local/share/pymobiledevice3/bin/pymobiledevice3 remote tunneld

mesh-logs:
	uvx meshtastic --port /dev/serial/by-id/usb-1a86_USB_Single_Serial_5927003171-if00 --noproto