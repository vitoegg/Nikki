# Nikki
✨ 基于 [`nikkinikki-org/OpenWrt-nikki`](https://github.com/nikkinikki-org/OpenWrt-nikki) 进行个性化调整的Nikki版本。

### 🖇️ 自定义修改
1. 同步上游代码后应用自定义 Nikki 内容
    > **Custom patches**: `maint/patches/`  
    > **Maintenance scripts**: `maint/scripts/`
2. `mihomo-meta` 跟踪 [MetaCubeX/mihomo](https://github.com/MetaCubeX/mihomo) release version，构建时按白名单裁剪冗余代理协议并为 `amd64` 启用 `GOAMD64=v3`
3. GeoIP nft 规则定期自动更新

### 🙏 致谢
感谢 [`nikkinikki-org/OpenWrt-nikki`](https://github.com/nikkinikki-org/OpenWrt-nikki) 提供 Nikki OpenWrt App，感谢 [`MetaCubeX/mihomo`](https://github.com/MetaCubeX/mihomo) 提供 Mihomo Core。
