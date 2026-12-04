# 首选频点生效与在线回切升级包

适用于装有 r19 蜂窝程序和巴龙管理包 `3.0.2-r4` 的 NRadio C2000Ultra。解压 `ultra-maintenance-20261204-2.tar.gz` 后，在路由器终端运行 `python3 install.py check` 检查版本，运行 `python3 install.py apply` 安装。要回退本包的更改，在同一目录运行 `python3 install.py rollback`。安装器保留现有 Web 设置和蜂窝偏好。

在“5G 锁频设置”手动点击“应用锁频”会短时断开蜂窝数据。模组在最终频点配置下重新注册，恢复拨号，再读回实际驻留。页面持续显示当前频点和 PCI，并保留上次操作结果。

已开启 `cell_preference`、设置首选频点并允许重选的设备，可选用 `cell_preference.main.online_return=1`。在备用频点上，后台以在线邻区和波束报告确认目标 ARFCN、SCS 上下文及 PCI。默认需连续三次测到同一候选，RSRP 至少为 −110 dBm，SINR 达到配置下限。实际回切前再查一次目标和无线空闲状态。回切需要重新注册，期间蜂窝数据可能短时中断。未测到目标或无线链路忙时继续使用备用。此选项出厂默认关闭。

[版本验证记录](https://github.com/YakumoRyu/nradio-c2000-ultra-firmware/releases/download/ultra-maintenance-20261204-2/VERIFICATION.json)
