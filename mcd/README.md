# NX MCD UDP 联调

当前整机使用 [16 项监测字段表](channels-monitoring.json)。NX 12 通过外部信号接口向 Go 后端发送 60 字节大端 UDP 数据报，后端接收后将反馈推送给浏览器和标准输出。

## 启动

在后端仓库根目录执行

```sh
go run . -mcd mcd/udp-nx12-monitoring.json
```

[控制台](http://127.0.0.1:8080/) 默认使用本机 HTTP。UDP 单独监听 `0.0.0.0:50000`，目标默认 `auto:50004`，接收首个合法报文后识别发送端。可复制配置为 `mcd/udp.local.json` 并修改本机地址和 Windows 目标，使用 `-mcd mcd/udp.local.json` 启动。`rx_manifest` 相对配置文件所在目录解析。

| NX UDP 设置 | 示例值 |
| --- | --- |
| Local IP / Port | Windows IP / 50004 |
| Remote IP / Port | Mac IP / 50000 |
| Send buffer size | 60 字节 |
| Byte order | Big endian |
| Update time | 0.02 s（20 ms） |

在控制台页头填写 Windows IP 和 UDP 发送端口后点击连接，可运行时切换目标。输入 `auto:50004` 可重新学习发送端。Mac 本地监听地址保留，新目标需要发送合法报文才能建立连接。录制期间先保存当前记录再切换目标。重启时使用配置文件中的目标地址。

## 报文和字段

16 项字段表来自 MCD UDP 交接包 16 项 20261221-005215，已与 NX 原生导出及 signal-table.csv 核对。布尔量位于偏移 0、1，偏移 2、3 为对齐填充，14 个大端 Float32 位于偏移 4 至 56。

| 字段组 | 数量 | 单位 |
| --- | ---: | --- |
| 入口、侧向红外触发 | 2 | bool |
| 入口、侧向红外距离 | 2 | mm |
| 输送带速度 | 1 | mm/s |
| 四个转动副角速度 | 4 | °/s |
| 四个转动副角度 | 4 | ° |
| 测试物料质心位置 | 3 | mm |

前两项对应当前电控数字输入，其余十四项为 MCD 仿真反馈。控制台保留各字段的工程单位，按角速度除以 6 显示转速（rpm）。更新 NX 发送映射时同步更新字段表。

通用二进制编解码支持 BOOL、BYTE、WORD、DWORD、INT、DINT、REAL、LREAL（DREAL 同义），整数和 IEEE 754 浮点数支持大小端。TX 与 RX 可独立定义。当前监测配置只接收数据，其他双向配置可按需定义 TX 字段从固件回放快照读取，idle、停止、完成时输出零。

## 状态与数据流

| 方法 | 路径 |
| --- | --- |
| GET | /api/v1/mcd |
| GET | /api/v1/mcd/signals |
| POST | /api/v1/mcd/target |

`GET /api/v1/mcd` 返回当前状态、原始报文、收发及拒绝计数、最近接收时间与诊断信息。`connected` 表示最近 `timeout_ms` 内收到合法数据，超时后反馈重置为 null。固定目标模式按配置验证发送端；自动模式根据首个合法帧学习实际发送端。`GET /api/v1/mcd/signals` 返回全部字段、偏移和单位。`POST /api/v1/mcd/target` 接收 `{"target":"192.168.42.209:50004"}`。

每个合法报文更新 HTTP 当前状态，`publish_interval_ms` 可限制标准输出及 WS `/api/v1/live` 的 `mcd` 消息推送频率。控制台合并高频更新，按秒保留原始数据样本。MCD 实时数据与固件回放使用各自的状态。

## 录制与回放

点击「录制 MCD」保存每帧合法 UDP 原始数据和相对时刻，点击「停止并保存」结束录制。在记录下拉框选择已保存录制后点击「回放录制」，按原始相对时间在网页显示反馈。

SQLite 的 `mcd_recordings` 和 `mcd_recording_frames` 表保存记录、完整字段布局与原始帧，因此两字节、1084 字节和 60 字节录制均可按各自布局重新播放。写盘异常时保留已提交帧并记录错误，非正常退出的录制标记为 interrupted。录制采样率独立于浏览器显示频率。

| 方法 | 路径（以 /api/v1/mcd 开头） |
| --- | --- |
| GET | /recordings |
| POST | /recordings |
| DELETE | /recording |
| GET | /recordings/{id}/signals |
| POST | /replay（JSON 请求包含 id） |
| DELETE | /replay |

记录回放通过 `mcd_replay` WebSocket 消息推送完整反馈快照。

## 代码与测试

UDP 连接、编解码、字段表和录制回放实现位于 [`internal/mcd`](../internal/mcd)，HTTP 接口位于 [`internal/httpapi`](../internal/httpapi)。旧 8 字节往返测试、2 字节红外和 1084 字节全量报文配置归档在 `internal/mcd/testdata`，供兼容性测试使用。

```sh
go test -run TestMCD -v ./internal/mcd ./internal/httpapi
```
