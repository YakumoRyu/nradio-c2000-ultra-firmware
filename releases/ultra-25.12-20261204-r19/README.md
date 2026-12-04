# Ultra 25.12 r19 完整固件

r19 将 5G 锁频点手动重新选区、管理页单选组修复和后台频点锁恢复编入 ROM，巴龙管理包版本为 `3.0.2-r4`。手动重选后，页面显示实际驻留的频点、PCI 和 RSRP。出厂配置保留通用默认值，首选频点由使用者设置。

本发布包含完整 sysupgrade 镜像和配套的离线软件包仓库。镜像沿用 r18 的 Linux 6.12.103 内核、板级设备树和无线驱动。离线仓库的 10 个软件源均经签名验证。

完整镜像列为预发布，整机刷写启动待验收。实机验收覆盖与镜像一致的管理程序、页面和后台选区程序。[安装说明](https://github.com/YakumoRyu/nradio-c2000-ultra-firmware/blob/ultra-25.12-20261204-r19/docs/INSTALL.md) · [版本验证记录](https://github.com/YakumoRyu/nradio-c2000-ultra-firmware/releases/download/ultra-25.12-20261204-r19/VERIFICATION.json)
