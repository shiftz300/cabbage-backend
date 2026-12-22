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

## 电机启停（NX 双向 UDP）

NX 12 支持通过 MCD 的输入信号改变速度控制对象的运行参数。Siemens 的 [MCD 信号映射培训资料（第 22–25 页）](https://www.automation.siemens.com/sce-static/learning-training-documents/tia-portal/digital-twin/sce-150-006-mcd-tia-com-digital-twin-at-education-signal-mapping-mcd-hs-darmstadt-0220-en.pdf) 使用 BOOL 输入控制 Speed Control 的 `active`，并通过另一输入设置速度。当前只需启停，启动速度沿用装配中的速度控制设置。

先在 Windows 的 NX 装配副本中建立下面三项 BOOL 型 MCD 输入信号，默认值 `false`。在 Signal Adapter（信号适配器）为对应的 Speed Control 选择 `active` 参数，并用输入信号直接赋值。送料和刀盘原装配包含 `sprocket_motor_SpeedControl(1)`、`Blade_Motor` 名称；主动滚筒需在 NX 中找到与 `roller_drive_HingeJoint(1)` 对应的速度控制对象，检查已有齿轮/速度约束后再建立映射。

| NX 接收信号（建议名称） | 对象 | 字节偏移 | 位 |
| --- | --- | ---: | ---: |
| `udp_cmd_feed_enabled` | 送料速度控制 | 0 | 0 |
| `udp_cmd_blade_enabled` | 刀盘速度控制 | 1 | 0 |
| `udp_cmd_roller_enabled` | 主动滚筒速度控制 | 2 | 0 |

在 External Signal Configuration → UDP 中给当前连接增加 **3 字节接收区**，保留原 60 字节发送区与大端序。将上述外部信号映射至 MCD 输入信号，保存后核对实际接收字段的类型、偏移和缓冲区大小。后端配置中的 `motor.*.enabled` 是对应三个字段的内部名称，UDP 线上按偏移传输布尔值。三字节是约定的后端发送布局，若 NX 导出显示其他对齐方式，先同步修改 `tx` 配置。

Mac 在 NX 配置完成后使用双向配置启动。

```sh
go run . -mcd mcd/udp-nx12-control.json
```

也可将该配置复制为 `udp.local.json` 并沿用本机及 Windows 地址。每 20 ms 发送完整命令帧，布尔量分别为 `0x01`（启用）或 `0x00`（停止驱动）。三个命令初始全为零，反馈超时、切换 UDP 目标或正常退出时清零。重连后需要重新发出启用命令。NX 停止驱动后的实际减速取决于模型的惯性、摩擦和约束；转速反馈用于观察运动是否停止。NX 接收端若需要在网络失联时主动停驱动，应配置自身的通信超时逻辑。

输送带 `BeltLoop` 行为脚本根据主动滚筒的角位移更新带速及挡条的位置，从动滚筒与输送带保留数值反馈。

控制台顶栏的电机控制区始终使用实时 UDP 数据。录制回放和固件样例不会触发手动电机命令。启用双向配置并收到合法回传后，启停按钮可用；监测配置下显示「未配置」。

```sh
curl -X PUT http://127.0.0.1:8080/api/v1/mcd/motors/feed \
  -H 'Content-Type: application/json' -d '{"enabled":true}'
curl -X PUT http://127.0.0.1:8080/api/v1/mcd/motors/feed \
  -H 'Content-Type: application/json' -d '{"enabled":false}'
```

`/motors/{id}` 接受 `feed`、`blade`、`roller`。返回的 `motor_commands` 表示后端请求状态，实际运动以反馈为准。未配置或启动时没有有效实时反馈返回 409。当前接收布局的实际 NX 联动需在 Windows 完成配置后验证。

## 状态与数据流

| 方法 | 路径 |
| --- | --- |
| GET | /api/v1/mcd |
| GET | /api/v1/mcd/signals |
| POST | /api/v1/mcd/target |
| PUT | /api/v1/mcd/motors/{id} |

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
