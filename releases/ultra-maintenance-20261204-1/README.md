# 5G 锁频点重选升级包

适用于使用 `at-webserver 3.0.2-r3` 和 r18 蜂窝选区程序的 NRadio C2000Ultra。升级后，在巴龙 Web 管理的“网络设置”选择“5G 锁定频点”，点击“应用锁频”。手动操作会短暂断开蜂窝数据。设备按当前注册运营商、所填频点和子载波间隔过滤小区，优先选择 RSRP 较高的目标，同强度时依次比较 SINR 和 RSRQ。页面会在恢复拨号并核对实际驻留后显示频点、PCI 和 RSRP。

下载并解压 `ultra-maintenance-20261204-1.tar.gz`，在解压后的目录用路由器终端执行以下命令。

```sh
python3 install.py check
python3 install.py apply
```

升级会保留现有 Web 和小区偏好配置。安装器在 `/overlay/ultra-hotfix-backups/nr-relock-20261204-r1/` 留存原软件包、后台程序和安装记录。已通过本包升级的设备可以在同一解压目录运行 `python3 install.py rollback` 回退。手动重选由“应用锁频”触发，后台分钟任务继续使用在线测量。

C2000Ultra 实机完成了一次手动重锁，从点击到页面确认用时 36.5 秒。刷新后仍为频点锁并允许重选，连续四轮定时检查保持同一服务小区，蜂窝 IPv4 和 IPv6 的 HTTPS 请求均成功。[版本验证记录](https://github.com/YakumoRyu/nradio-c2000-ultra-firmware/releases/download/ultra-maintenance-20261204-1/VERIFICATION.json)
