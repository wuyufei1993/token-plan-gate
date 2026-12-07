# 上游模型人民币参考价

目录于 2026-12-06 核对，百炼 Kimi 模型于 2026-12-07 补充。千问、GLM、DeepSeek、百炼 Kimi 及媒体模型使用阿里云百炼华北 2（北京）的实时推理目录价。Kimi Code 别名使用对应产品的人民币按量价作参考。Token Plan 订阅以 Credits 计量，实际扣减以百炼控制台用量为准。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [Token Plan 用量与额度](https://help.aliyun.com/zh/model-studio/token-plan-usage-quota) · [Kimi Code 模型配置](https://www.kimi.com/code/docs/kimi-code/models.html)

## 千问与 GLM

价格单位为元／百万 Token。阶梯由单次请求的输入 Token 总数决定，选中的档位适用于整次请求。表中的显式缓存写入价按对应缓存用量单独计算。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [上下文缓存计费](https://help.aliyun.com/zh/model-studio/context-cache)

| 上游 ID | 请求输入长度 | 输入 | 输出 | 隐式缓存命中 | 显式缓存命中／写入 | 来源 |
| --- | --- | ---: | ---: | ---: | --- | --- |
| `auto` | 由实际模型决定 | — | — | — | — | [Token Plan 自动匹配底层模型](https://help.aliyun.com/zh/model-studio/token-plan-personal-overview) |
| `qwen4-max` | 至 1M | 10 | 30 | 0.5 | 0.5／12.5（5 分钟）、20（1 小时） | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen4-max-preview` | 同 `qwen4-max` | 10 | 30 | 0.5 | 同 `qwen4-max` | [Token Plan 下线与重定向记录](https://help.aliyun.com/zh/model-studio/token-plan-product-updates) |
| `qwen3.8-max` | 至 1M | 12 | 36 | 1.5 | 1／15 | [Qwen3.8-Max](https://help.aliyun.com/zh/model-studio/qwen3-8-max) |
| `qwen3.8-flash` | 至 1M | 0.8 | 2.7 | 0.1 | 0.1／1.25 | [Qwen3.8-Flash](https://help.aliyun.com/zh/model-studio/qwen3-8-flash) |
| `qwen3.7-max` | 至 1M | 12 | 36 | 2.4 | 1.2／15 | [Qwen3.7-Max](https://help.aliyun.com/zh/model-studio/qwen3-7-max) |
| `qwen3.7-plus` | 至 256K | 2 | 8 | 0.4 | 0.2／2.5 | [Qwen3.7-Plus](https://help.aliyun.com/zh/model-studio/qwen3-7-plus) |
| `qwen3.7-plus` | 超过 256K 至 1M | 6 | 24 | 1.2 | 0.6／7.5 | [Qwen3.7-Plus](https://help.aliyun.com/zh/model-studio/qwen3-7-plus) |
| `qwen3.6-plus` | 至 256K | 2 | 12 | — | 0.2／2.5 | [Qwen3.6-Plus](https://help.aliyun.com/zh/model-studio/qwen3-6-plus) |
| `qwen3.6-plus` | 超过 256K 至 1M | 8 | 48 | — | 0.8／10 | [Qwen3.6-Plus](https://help.aliyun.com/zh/model-studio/qwen3-6-plus) |
| `qwen3.6-flash` | 至 256K | 1.2 | 7.2 | — | 0.12／1.5 | [Qwen3.6-Flash](https://help.aliyun.com/zh/model-studio/qwen3-6-flash) |
| `qwen3.6-flash` | 超过 256K 至 1M | 4.8 | 28.8 | — | 0.48／6 | [Qwen3.6-Flash](https://help.aliyun.com/zh/model-studio/qwen3-6-flash) |
| `glm-5` | 至 32K | 4 | 18 | 0.8 | — | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存规则](https://help.aliyun.com/zh/model-studio/context-cache) |
| `glm-5` | 超过 32K 至 198K | 6 | 22 | 1.2 | — | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存规则](https://help.aliyun.com/zh/model-studio/context-cache) |
| `glm-5.1` | 至 32K | 6 | 24 | 1.2 | 0.6／7.5 | [GLM-5.1](https://help.aliyun.com/zh/model-studio/glm-5-1) |
| `glm-5.1` | 超过 32K 至 200K | 8 | 28 | 1.6 | 0.8／10 | [GLM-5.1](https://help.aliyun.com/zh/model-studio/glm-5-1) |
| `glm-5.2` | 单一档位 | 8 | 28 | 2 | — | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存规则](https://help.aliyun.com/zh/model-studio/context-cache) |
| `glm-5.3` | 单一档位 | 8 | 28 | 2 | — | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存规则](https://help.aliyun.com/zh/model-studio/context-cache) |
| `glm-5.4` | 单一档位 | 8 | 28 | 2 | — | 初始化费率沿用 `glm-5.3` |

百炼价目表另外列出 `qwen3.7-plus` 的限时八折。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing)

## Token Plan 初始峰谷规则

本地人民币估算采用目录单价作为基准，并预填 Token Plan 的限时夜间倍率。阿里云按北京时间（UTC+8）计算，08:00 至 22:00 为峰时，倍率为 1，22:00 至次日 08:00 为谷时。网关按运行环境的本地时间套用预填时段。初始配置采用个人版权益，团队版的千问两款模型按标准倍率。 [个人版订阅与权益](https://help.aliyun.com/zh/model-studio/token-plan-personal-overview) · [团队版订阅与权益](https://help.aliyun.com/zh/model-studio/token-plan-team-overview)

| 模型 ID | 个人版谷时倍率 | 团队版谷时倍率 |
| --- | ---: | ---: |
| `qwen3.8-max`、`qwen3.8-flash` | 0.4 | 1 |
| `deepseek-v4-pro-0813`、`deepseek-v4-flash-0731`、`deepseek-v4.1-flash`、`deepseek-v4.1-flash-1017` | 0.5 | 0.5 |

升级时，旧版账本会为仍使用目录单价且缺少峰谷配置的模型补齐初始规则。也可通过模型配置中的「查看参考价」把费率和峰谷规则填入草稿。

## DeepSeek

百炼每日 08:00 至 22:00 为忙时，22:00 至次日 08:00 为闲时，使用北京时间（UTC+8）及响应结束时刻。下表价格顺序为输入／输出／缓存命中，单位为元／百万 Token。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [上下文缓存计费](https://help.aliyun.com/zh/model-studio/context-cache)

| 上游 ID | 忙时 | 闲时 | 来源 |
| --- | --- | --- | --- |
| `deepseek-v4.1-flash` | 2／8／0.04 | 1／4／0.02 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存费率为对应时段输入价的 2%](https://help.aliyun.com/zh/model-studio/context-cache) |
| `deepseek-v4.1-flash-1017` | 2／8／0.04 | 1／4／0.02 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) · [缓存费率为对应时段输入价的 2%](https://help.aliyun.com/zh/model-studio/context-cache) |
| `deepseek-v4-pro-0813` | 9／27／0.90 | 4.5／13.5／0.45 | [DeepSeek-V4-Pro-0813](https://help.aliyun.com/zh/model-studio/deepseek-v4-pro) |
| `deepseek-v4-flash-0731` | 3／9／0.30 | 1.5／4.5／0.15 | [百炼智能路由模型价格](https://help.aliyun.com/zh/model-studio/model-routing) |
| `deepseek-v4-pro` | 12／24／1 | 12／24／1 | [DeepSeek-V4-Pro](https://help.aliyun.com/zh/model-studio/deepseek-v4-pro) |

百炼 `deepseek-v4.1-flash` 的单独模型页仍列 ¥0.20／¥0.10 的缓存命中价。上表采用百炼缓存规则页明确对两个 4.1 Flash ID 生效的 2% 费率。 [Flash 模型页](https://help.aliyun.com/zh/model-studio/deepseek-v4-1-flash) · [上下文缓存计费](https://help.aliyun.com/zh/model-studio/context-cache)

DeepSeek 自营 API 的现行高峰覆盖工作日 09:00–12:00、14:00–18:00（北京时间，中国法定节假日除外），其余时段按半价。自营 Flash 对应 1017 快照，忙时为 2／8／0.04，自营 Pro 对应 0813 快照，忙时为 9／27／0.30。DeepSeek 在北京时间 2025-09-06 00:00 结束上一轮闲时优惠，并在 2026-08-17 00:00 随 V4 正式版恢复峰谷计费。百炼参考价使用上表的日程和模型 ID。 [DeepSeek 自营 API 价格](https://api-docs.deepseek.com/zh-cn/quick_start/pricing/) · [V3.1 调价](https://api-docs.deepseek.com/news/news250821/) · [V4 调价](https://api-docs.deepseek.com/news/news260813/)

## 百炼 Kimi

价格单位为元／百万 Token。下表采用百炼华北 2（北京）目录价，隐式缓存命中按输入单价的 20% 计。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing#kimi) · [上下文缓存计费](https://help.aliyun.com/zh/model-studio/context-cache)

| 上游 ID | 输入 | 输出 | 隐式缓存命中 |
| --- | ---: | ---: | ---: |
| `kimi-k2.5` | 4 | 21 | 0.8 |
| `kimi-k2.6` | 6.5 | 27 | 1.3 |
| `kimi-k2.7-code` | 6.5 | 27 | 1.3 |

## Kimi Code

配置的上游还公开了六个 Kimi Code 订阅 ID。下表按官方别名映射引用对应模型的人民币按量价，单位为元／百万 Token。Kimi Code 会员本身用订阅额度，`k3` 的 1M 上下文档与 `k3-256k` 的 256K 档使用相同基座，官方称前者会员额度消耗约为后者两倍。 [Kimi Code 模型配置](https://www.kimi.com/code/docs/kimi-code/models.html) · [Kimi API 计费](https://platform.kimi.com/docs/pricing/chat)

| 上游 ID | 对应模型 | 输入 | 输出 | 缓存命中 | 写入 5 分钟／1 小时 | 来源 |
| --- | --- | ---: | ---: | ---: | --- | --- |
| `k3` | K3 | 20 | 100 | 2 | 20／40 | [Kimi 中国 API 价](https://www.kimi.com/resources/kimi-k3-1-pro-pricing) |
| `k3-256k` | K3（256K） | 20 | 100 | 2 | 20／40 | [Kimi 中国 API 价](https://www.kimi.com/resources/kimi-k3-1-pro-pricing) |
| `k3.1-pro` | K3.1 Pro | 13 | 68 | 1.3 | 13／26 | [Kimi 中国 API 价](https://www.kimi.com/resources/kimi-k3-1-pro-pricing) |
| `k3.1-pro-highspeed` | K3.1 Pro Highspeed | 26 | 136 | 1.3 | 26／52 | [Kimi 中国 API 价](https://www.kimi.com/resources/kimi-k3-1-pro-pricing) |
| `kimi-for-coding` | K2.8 Preview | 6.5 | 27 | 1.7 | — | [腾讯云发布的模型价格](https://cloud.tencent.com/document/product/1759/127343) · [百炼缓存比率](https://help.aliyun.com/zh/model-studio/context-cache) |
| `kimi-for-coding-highspeed` | K2.7 Code Highspeed | 13 | 54 | 2.6 | — | [百炼上由月之暗面提供的模型](https://help.aliyun.com/en/model-studio/kimi-k2-7-code-highspeed) |

## 图像、视频与语音

| 上游 ID | 北京目录价 | 来源 |
| --- | --- | --- |
| `qwen-image-2.0` | ¥0.20／输出图 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen-image-2.0-pro` | ¥0.50／输出图 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen-image-3.0-pro` | ¥0.02／输入图，输出 1K 为 ¥0.25／图、2K 为 ¥0.50／图 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `wan2.7-image` | ¥0.20／输出图 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `wan2.7-image-pro` | ¥0.50／输出图 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `wan3.0-video` | 按输入加输出视频总秒数计价，输出 480P 为 ¥0.30／秒、720P 为 ¥0.60／秒、1080P 为 ¥1.20／秒 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen-audio-3.0-asr-flash` | ¥0.00022／输入音频秒，仅输入计费 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen-audio-3.0-tts-plus` | ¥1.40／万输入字符，仅输入计费。汉字按两个字符计，SSML 标签本身免计 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |
| `qwen-audio-3.0-realtime-plus` | 元／百万 Token，文本输入 5、音频输入 40、文本输出 40、音频输出 150 | [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing) |

这些媒体费率需要对应的调用用量，比如图片张数、视频分辨率与秒数，或者按模态拆分的音频与文本 Token。单一输入和输出 Token 总量不足以重建这些模型的目录价。 [百炼模型价格](https://help.aliyun.com/zh/model-studio/model-pricing)
