# 仓内副本说明（fork of wlynxg/anet）

## 为什么拷进来

`internal/liveturn` 引入的 `github.com/pion/turn/v4` 间接依赖 `github.com/wlynxg/anet`。
anet 的 Android 实现（`interface_android.go`）用两处 `//go:linkname` 直接改写 Go 标准库
和 x/net 里的私有缓存（`net.zoneCache`、`golang.org/x/net/internal/socket.zoneCache`），
在 `GOOS=android GOARCH=arm64 CGO_ENABLED=0` 下链接器报：

```
link: github.com/wlynxg/anet: invalid reference to net.zoneCache
```

导致 Android arm64 的 Go 二进制（Termux 用的发布产物）编不出来。上游最新版本
（v0.0.5，也是当时唯一的可用版本）没有修掉，所以拷进仓里改一处。

## 来源

- 仓库：https://github.com/wlynxg/anet
- 基线：v0.0.5
- 许可证：MIT，见同目录 LICENSE

## 改动

`interface_android.go`：删掉两处 `go:linkname` 注释（`zoneCache` → `net.zoneCache`、
`zoneCacheX` → `golang.org/x/net/internal/socket.zoneCache`），把两个变量改成本包
私有的同名变量。接口列表的更新逻辑不变，只是不再往标准库的缓存里写。
