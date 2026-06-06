TREADMILL_MAC    := C6:51:0D:40:56:7A
CENTRAL_ADAPTER  := hci2
PERIPHERAL_ADAPTER := hci1

.PHONY: build run

build:
	go build -o nordic_crack .

run: build
	./nordic_crack \
		--treadmill-mac $(TREADMILL_MAC) \
		--central-adapter $(CENTRAL_ADAPTER) \
		--peripheral-adapter $(PERIPHERAL_ADAPTER)
