# Cabbage · NX 12 MCD UDP 控制协议 v2

这份协议用于 Windows NX 12 装配的单次配置。Go 后端已实现并通过本机模拟对端测试。Windows 完成以下设置和模型内自查后，可直接启动仿真与 Mac 控制台联调。

## 1. 固定连接

| 设置 | Windows / NX 12 |
| --- | --- |
| 本地 IP | `192.168.42.209` |
| 本地 UDP 端口 | `50004` |
| 对端 IP | `192.168.42.210` |
| 对端 UDP 端口 | `50000` |
| Send buffer（NX → Mac） | **60 字节** |
| Receive buffer（Mac → NX） | **2 字节** |
| 数据格式 | UDP 单播，大端，连续二进制，无报文头 |
| 更新周期 | `0.02 s`（20 ms） |

使用现有 Cabbage UDP 连接，保留已设置的 16 项 NX 输出，接收区仅包含两项电机 MCD 输入。IP 及端口与当前后端配置一致。

## 2. 新增 Mac → NX 控制字段

两个 BOOL 各占一个字节、只使用 bit 0。完整报文始终是 2 字节，初始为 `00 00`。`01` 启用速度控制，`00` 停止驱动。每个字节的其余位保持 0。

| NX 外部输入信号名 | NX 类型 | 字节偏移（从 0 开始） | 位 | 映射目标 |
| --- | --- | ---: | ---: | --- |
| `udp_cmd_feed_enabled` | BOOL | 0 | 0 | 送料电机速度控制的 `active` |
| `udp_cmd_blade_enabled` | BOOL | 1 | 0 | 刀盘电机速度控制的 `active` |

| 完整十六进制报文 | 送料 | 刀盘 |
| --- | --- | --- |
| `00 00` | 停 | 停 |
| `01 00` | 启 | 停 |
| `00 01` | 停 | 启 |
| `01 01` | 启 | 启 |

每帧包含全部两路的当前状态，可连续重复发送。启停采用电平语义，后端会保持每路命令直到再次操作或收到连接超时。两个滚轮均由链条传动，只有角度和转速反馈。

## 3. Windows 装配及启动器更新

1. 停止仿真，在 NX 12 装配副本中打开现有 `CabbageTelemetry` UDP 连接。设置 Receive buffer 为 2 字节，保留第 2 节两个输入字段及偏移。Send buffer 继续为 60 字节。
2. 移除旧版 `udp_cmd_roller_enabled` 的 UDP 映射、符号表条目以及 `MCD_UDP_Control` 信号适配器中对应的输入和 `enable_2` 参数公式，然后删除此前新增的 `roller_drive_UDP_SpeedControl`。保留 `roller_drive_HingeJoint(1)`、`roller_idle_HingeJoint(1)`、原有链条机械耦合以及 `BeltLoop` 脚本。
3. 保留送料电机 `sprocket_motor_SpeedControl(1)` 与刀盘 `Blade_Motor` 的 BOOL 输入及 `active` 公式，默认值均为 `false`，启动速度沿用原模型设置。
4. 如果使用自动启动交接包，修改 `Configure_MCD_UDP_NX12.cs` 中的控制名称、对象、关节列表和信号适配器构建逻辑，使其创建并校验两项命令，不再创建滚轮 Speed Control。同步修改 `SetConnectionInformation` 接收长度、`receive_packet_bytes`、验证日志及 `nx_autostart/CabbageUdpAutostart.cs` 的接收长度检查为 2，重新构建 Windows 端 NX 扩展。便携启动脚本也应按 2 字节、2 个命令检查。旧三字节接收配置不能与 v2 双向联调。
5. 在 NX 信号监视器检查两个控制输入及速度反馈。送料启动时观察链传动滚轮随链条转动，刀盘独立启停。确认未增加滚轮的独立动力约束。

参考 Siemens 官方 [MCD 信号映射培训资料](https://www.automation.siemens.com/sce-static/learning-training-documents/tia-portal/digital-twin/sce-150-006-mcd-tia-com-digital-twin-at-education-signal-mapping-mcd-hs-darmstadt-0220-en.pdf) 的 Signal Adapter、Speed Control 示例（第 22–25 页）。

## 4. NX → Mac 现有 60 字节反馈

完整保留以下旧协议。两个 BOOL 在偏移 0、1，偏移 2、3 为填充。剩余 14 个字段均为大端 IEEE 754 Float32。表中的原始单位是线上实际数值单位，后端按字段表换算为网页单位。

| NX 输出信号名 | 字节偏移 | 报文类型 | 原始单位 |
| --- | ---: | --- | --- |
| `udp_infeed_entry_distancesensor_1_triggered` | 0 | BOOL bit 0 | — |
| `udp_infeed_side_distancesensor_1_triggered` | 1 | BOOL bit 0 | — |
| `udp_infeed_entry_distancesensor_1_distance_mm` | 4 | Float32 BE | m |
| `udp_infeed_side_distancesensor_1_distance_mm` | 8 | Float32 BE | m |
| `udp_belt_transportsurface_parallel_speed_mm_s` | 12 | Float32 BE | m/s |
| `udp_sprocket_motor_hingejoint_1_speed_deg_s` | 16 | Float32 BE | rad/s |
| `udp_blade_joint_speed_deg_s` | 20 | Float32 BE | rad/s |
| `udp_roller_drive_hingejoint_1_speed_deg_s` | 24 | Float32 BE | rad/s |
| `udp_roller_idle_hingejoint_1_speed_deg_s` | 28 | Float32 BE | rad/s |
| `udp_sprocket_motor_hingejoint_1_angle_deg` | 32 | Float32 BE | rad |
| `udp_blade_joint_angle_deg` | 36 | Float32 BE | rad |
| `udp_roller_drive_hingejoint_1_angle_deg` | 40 | Float32 BE | rad |
| `udp_roller_idle_hingejoint_1_angle_deg` | 44 | Float32 BE | rad |
| `udp_test_block_com_x_mm` | 48 | Float32 BE | m |
| `udp_test_block_com_y_mm` | 52 | Float32 BE | m |
| `udp_test_block_com_z_mm` | 56 | Float32 BE | m |

## 5. 联调完成条件

- Windows 直接按本协议保存 NX 配置，并确认两项输入信号在运行时正确映射。保留当前 16 项数据发送，使用现有实时 UDP 数据流作为运动反馈。
- Mac 已预置 `udp-nx12-control.json` 双向布局。启动后控制台显示两个独立的启停命令与实际速度；首次收到有效 60 字节反馈后允许启用电机。
- 本次接受的交付结果为电机控制与监测正常运行。Windows 端仅需本地确认上述字段及行为，无需另行导出或发送配置交接包。
