# NX MCD UDP 联调

Go 后端作为 UDP 对端，使用 MCD 的外部信号接口交换二进制数据。NX 和后端可分别运行在 Windows 和 macOS 上。示例配置用于第一轮联调，字段、长度、字节序和周期均可调整。现阶段已用本机模拟对端验证，NX 12 实际报文仍待现场核对。

## 1. Mac 后端

在仓库根目录执行

```sh
go run . -mcd mcd/udp.json
```

[控制台](http://127.0.0.1:8080/) 可正常播放两个样例。API Ref 搜索 `mcd` 可以读取连接状态与反馈。

```sh
curl -sS http://127.0.0.1:8080/api/v1/mcd
```

`udp.json` 默认使用环回地址，便于在一台电脑上测试。连接另一台 Windows 电脑时，复制一份配置，修改两个地址，然后用 `-mcd` 指向新文件。举例，若 Mac IP 是 192.168.1.10，Windows IP 是 192.168.1.20：

| 配置项 | 示例值 |
| --- | --- |
| `local` | `192.168.1.10:50000` |
| `remote` | `192.168.1.20:50001` |

若 Windows IP 尚未知，可将 remote 设置为 `auto:50001`，后端会等待 NX 发来首个合法报文，并将发送端点锁定至本次服务结束。指令发往同一个 IP 的 50001 端口，NX 的实际发送源端口可以不同。以上 IP 仅为示例，以各自网卡地址为准。Mac HTTP 仍监听 127.0.0.1:8080，UDP 使用配置里的独立端口。若系统防火墙拦截 UDP，允许对应的应用与端口。

## 整机正式装配

正式 NX 12 装配 CabbageTelemetry 的字段表保存在 [channels.json](channels.json)，共 271 项，报文 1084 字节，大端序。文件来自 NX 配置工具导出的 mcd_udp_channels.json，保留全部原始信号、对象、属性、偏移和单位换算，局域网地址由本地配置提供。

```sh
go run . -mcd mcd/udp-nx12.json
```

正式配置启用只接收模式，自动识别发送端，且不向 NX 发送控制指令。若已知 Windows 实际地址，可将 remote 指定为其实际发送地址。配置中的 rx_manifest 路径相对于配置文件。更新 NX 外部信号配置后应同步替换字段表。

GET /api/v1/mcd/signals 提供字段定义，GET /api/v1/mcd 的 feedback 按原始 NX 信号名返回已经转换至字段单位的值。布尔量取 bit 0，float32 按字段表换算为 mm、mm/s、°、°/s。网页顶部的转速由对应角速度除以 6 换算并保留方向符号。右侧信号明细按机构、链节转动、挡条位置与链节位置分组，显示中文名称、NX 原字段、当前值、单位及字节偏移。

以下章节的 8 字节配置用于最初的独立往返测试。

## 2. Windows / NX 12

打开总装副本并切换至机电概念设计，在外部信号配置（External Signal Configuration）中创建 UDP 单播连接。

| NX UDP 连接设置 | 示例值 |
| --- | --- |
| Local IP / Port | Windows IP / 50001 |
| Remote IP / Port | Mac IP / 50000 |
| Receive buffer size | 8 字节 |
| Send buffer size | 8 字节 |
| Update time | 0.02 s（20 ms） |

然后创建以下外部信号，并在信号映射（Signal Mapping）中连接 MCD 内部信号。若版本允许选择字节序，先选 little endian。第一轮仅将 `playing` 的输入值在模型中复制到测试输出 `echo`，验证两条数据方向后再关联电机、传感器和仿真转速。

### Mac → NX（NX 接收区）

| 名称 | NX 类型 | 字节偏移 | 位偏移 | 值 |
| --- | --- | ---: | ---: | --- |
| playing | BOOL | 0 | 0 | 后端回放中 |
| blade_enable | BOOL | 1 | 0 | 刀盘使能命令 |
| conveyor_enable | BOOL | 2 | 0 | 输送使能命令 |
| conveyor_pwm | REAL | 4 | — | 输送 PWM 比例，0～1 |

### NX → Mac（NX 发送区）

| 名称 | NX 类型 | 字节偏移 | 位偏移 | 值 |
| --- | --- | ---: | ---: | --- |
| echo | BOOL | 0 | 0 | 测试回传 |
| entry | BOOL | 1 | 0 | 入口传感器触发 |
| side | BOOL | 2 | 0 | 第二路传感器触发 |
| roller_rpm | REAL | 4 | — | 仿真滚筒转速，rpm |

先启动 Mac 后端，再启动 NX 仿真。浏览器选 cut-mock-01 后点击回放，观察 `playing` 和 `echo`。第一帧刀盘命令为 0，第 2 秒变为 1，第 4.1 秒回到 0。未映射的字段只用于报文占位。MCD 实际使用的运动参数和单位需在模型内确认，PWM 比例不可直接当作转速。

NX 12 不同维护版本的菜单和字节布局需以本机界面为准。可参考 [西门子 MCD 通信与信号映射培训资料](https://www.automation.siemens.com/sce-static/learning-training-documents/tia-portal/digital-twin/sce-150-006-mcd-tia-com-digital-twin-at-education-signal-mapping-mcd-hs-darmstadt-0820-zh.pdf)。

## 3. 报文与配置

- 每个 UDP datagram 对应一整块数据区，示例无额外帧头。TX/RX 长度独立。偏移从 0 开始，可保留空字节。BOOL 使用指定的 bit（默认 0）。
- 类型支持 BOOL、BYTE、WORD、DWORD、INT、DINT、REAL、LREAL（DREAL 同义）。整数与 IEEE 754 浮点使用 `byte_order`（little 或 big）。
- TX 的 signal 从后端当前快照读取，`playing` 为回放运行标志。周期由 `interval_ms` 指定。若尚未确认 NX 的接收信号映射，可省略 `tx` 启用仅接收模式，后端不会向 NX 发送任何数据。idle、停止、完成和未收到值时，相应字段写零。正常退出时会尝试发送最后一帧全零。
- RX 的 signal 是反馈名称，独立于固件信号字典。固定对端模式接受配置中的 IP 与源端口。自动对端模式通过首个合法报文确定 IP 和实际发送端口，随后校验该发送端点。两种模式均要求数据报长度正确且可完整解码。包含非有限浮点值的帧会被拒绝。
- UDP 无交付保证，当前实现周期刷新整个信号区。MCD 需要独立处理停止仿真、通信超时和旧命令失效；当前没有实机控制链路。

## 4. 后端状态

`GET /api/v1/mcd` 返回 UDP 状态。未传入 `-mcd` 时 enabled 为 false。

- connected 表示此前 timeout_ms（默认 500 ms）内收到合法回传。
- tx_packets、rx_packets、rejected_packets 为本次服务启动后的累计数量。
- tx_hex、rx_hex 为最近收发的原始报文十六进制数据，last_rx 为最近合法回传的 UTC 时间。rx_peer 为已识别的发送端，last_peer、last_bytes 和 reject_reason 用于诊断报文来源、长度及最近拒绝原因。
- feedback 为当前 MCD 仿真反馈，连接超时后变为 null。tx_error、rx_error 提供最近错误诊断。

可设置 publish_interval_ms（0～1000 ms）限制状态流推送频率，HTTP 当前状态仍随每帧更新。启用 UDP 后，标准输出及现有 WebSocket `/api/v1/live` 也会在反馈变化、收发异常、连接变化和每秒心跳时推送 `{"type":"mcd","data":状态}`。控制台的 MCD 表格直接展示最新反馈，左侧日志每秒保留一份完整 JSON 样本，连接或错误状态变化时立即记录；点击展开可查看原始数据。页面合并高频更新并限制日志留存，HTTP 与标准输出保持原来的数据流。MCD 回传不写入固件快照和 SQLite 回放历史。

## 5. 本机自动测试

```sh
go test -run 'TestMCD' -v .
```

测试用另一 UDP socket 模拟 MCD，验证回放数据发送、合法反馈接收、字节序、错误包、超时、HTTP 状态、回放停止归零。
