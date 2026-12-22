module github.com/svanichkin/saycore

go 1.27.4

require (
	filippo.io/edwards25519 v1.2.0
	github.com/VoiceBlender/goamr-nb v1.1.0
	github.com/danieldonoghue/govoip-dsp v0.1.0-rc.2
	github.com/fsnotify/fsnotify v1.9.0
	github.com/godbus/dbus/v5 v5.2.4
	github.com/gotranspile/g722 v0.0.0-20240123003956-384a1bb16a19
	github.com/svanichkin/babe v0.5.3
	github.com/svanichkin/gocam v0.6.3
	github.com/svanichkin/keyvault v0.2.0
	github.com/svanichkin/sayproto v0.1.0
	github.com/svanichkin/ygg v0.7.3
	github.com/thesyncim/gopus v0.2.2
	github.com/yggdrasil-network/yggdrasil-go v0.5.15
	golang.org/x/crypto v0.61.0
	golang.org/x/image v0.45.0
	golang.org/x/net v0.65.0
	golang.org/x/sys v0.51.0
	gvisor.dev/gvisor v0.0.0-20261211183550-f1f2ead70338
)

require (
	github.com/Arceliar/ironwood v0.0.0-20261023231900-0712eccbb962 // indirect
	github.com/Arceliar/phony v0.0.0-20220903101357-530938a4b13d // indirect
	github.com/bits-and-blooms/bitset v1.30.0 // indirect
	github.com/bits-and-blooms/bloom/v3 v3.7.2 // indirect
	github.com/bronlabs/bron-crypto v0.1.1-0.20261204173228-8090f5eb4944 // indirect
	github.com/bronlabs/errs-go v0.2.2 // indirect
	github.com/coder/websocket v1.8.16 // indirect
	github.com/cronokirby/saferith v0.33.0 // indirect
	github.com/fxamacker/cbor/v2 v2.9.0 // indirect
	github.com/gologme/log v1.3.0 // indirect
	github.com/google/btree v1.1.3 // indirect
	github.com/hjson/hjson-go/v4 v4.7.1 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/quic-go/quic-go v0.66.0 // indirect
	github.com/wlynxg/anet v0.0.5 // indirect
	github.com/x448/float16 v0.8.4 // indirect
	golang.org/x/exp v0.0.0-20261210151726-b1bff2ab1152 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/time v0.16.0 // indirect
)

replace github.com/Arceliar/ironwood => github.com/svanichkin/ironwood v0.0.0-20261211200108-1a907d44bc41

replace golang.org/x/crypto => github.com/svanichkin/crypto v0.61.1-0.20261212062024-fed9ff9ea718
