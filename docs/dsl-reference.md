# Go DSL 参考

## 基本原则

编译器接受的是静态可分析的 Go 子集，而不是任意合法 Go 程序。所有 Sonolus API 通过 `go/types.Object` 身份与 catalog 项匹配，因此 import alias 合法，同名用户函数不能伪造 intrinsic 或资源 constructor。

引擎 `package main` 只是 compiler 输入，不是可通过普通 Go 执行来观察玩法行为的程序。`sonolus` 目录及其模式子包全部是 API 声明桩；函数体只用于 Go 类型检查，实际语义由 frontend lowering 与 catalog 决定。即使引擎源码能够被 `go build` 或 `go run` 接受，零值返回和空操作也不代表最终 EngineData 或 Sonolus Runtime 行为。

四种模式使用 build tag `play`、`watch`、`preview`、`tutorial` 独立加载。未带模式 tag 的文件会进入每种模式。

将引擎包里的 `main`、`init` 函数体留空。需要执行的初始化放到对应模式的 `Preprocess`。包级空白变量的初值不能调用普通函数或方法，即使函数没有副作用。类型转换、内置函数和 `var _ I = (*T)(nil)` 这样的接口实现断言仍可用。

编译器会先检查声明。修复这些错误后再检查回调。声明中的名称必须是有效的 UTF-8。

## Development Level

`sonolus.LevelFile` 是 `dev` 命令识别的 embed 声明桩，不进入 callback lowering 或 `compiler.Artifacts`：

```go
//sonolus:level basic
//go:embed basic.json
var BasicLevel sonolus.LevelFile
```

每个变量必须恰好 embed 一个 LevelData JSON。可以声明多个开发关卡；多关卡时每个 `//sonolus:level` 必须带一个唯一 item name，显示标题由变量名拆分生成。单个无参数声明继续映射为 `dev` / `Dev Level`。全部声明必须同时对 Play、Watch、Preview 可见，变量、item name 与 embed 文件在三个模式中必须一致；加载器按变量名稳定排序，并逐个执行三模式 archetype/import 和实体引用校验。任一关卡失败都不会替换 `dev` 当前提供的完整成功快照。

## 名称型资源

资源由嵌入强类型 marker 的结构和唯一 singleton 变量声明：

```go
type SkinData struct {
	sonolus.SkinResource

	Note    sonolus.Sprite
	Digits  [10]sonolus.Sprite
}

var Skin = &SkinData{
	SkinResource: sonolus.SkinResource{RenderMode: sonolus.RenderModeStandard},
	Note: sonolus.SkinSprite("#NOTE_HEAD_CYAN"),
	Digits: [10]sonolus.Sprite{
		sonolus.SkinSprite("digit-0"),
		sonolus.SkinSprite("digit-1"),
		sonolus.SkinSprite("digit-2"),
		sonolus.SkinSprite("digit-3"),
		sonolus.SkinSprite("digit-4"),
		sonolus.SkinSprite("digit-5"),
		sonolus.SkinSprite("digit-6"),
		sonolus.SkinSprite("digit-7"),
		sonolus.SkinSprite("digit-8"),
		sonolus.SkinSprite("digit-9"),
	},
}
```

支持的名称型资源和 constructor：

| Marker | 字段类型 | Constructor |
|---|---|---|
| `sonolus.SkinResource` | `sonolus.Sprite` | `sonolus.SkinSprite(name)` |
| `sonolus.EffectResource` | `sonolus.Clip` | `sonolus.EffectClip(name)` |
| `sonolus.ParticleResource` | `sonolus.Effect` | `sonolus.ParticleEffect(name)` |
| `sonolus.InstructionResource` | `sonolus.Text` | `sonolus.InstructionText(name)` |
| `sonolus.InstructionIconResource` | `sonolus.Icon` | `sonolus.InstructionIcon(name)` |

Handle 是空结构，用户无法直接指定 ID。名称只从准确 constructor 调用的静态字符串参数中提取。字段顺序和定长数组元素顺序决定连续资源 ID。

除[未指定的判定区间](#bucket)外，使用句柄前先选择已声明的资源字段。可让辅助函数返回句柄，或在资源中声明定长数组再按下标选取。查找函数有成功返回句柄的分支时，失败分支可以裸 `return`，调用方应先检查成功标志。不要复制整个资源、对它取地址或通过资源结构体的方法选取资源。

实体字段、关卡内存和关卡数据不能声明 `Sprite`、`Clip`、`Effect`、`Bucket`、`Icon` 或 `Text` 字段，即使从未读取也会报错。流的存储条件见 [Replay Streams](#replay-streams)。

`Sprite.Exists()`、`Clip.Exists()` 与粒子 `Effect.Exists()` 分别映射 `HasSkinSprite`、`HasEffectClip`、`HasParticleEffect`，对应 Py 的 `is_available`，用于在资源包缺少可选资源时选择 fallback。

`Sprite.Draw` 与 `DrawCurved*` 的单个 `z` 会同时写入 Sonolus `Draw` 的 z1..z4。需要多键排序时使用 `DrawZ`、`DrawCurvedBZ`、`DrawCurvedTZ`、`DrawCurvedLZ`、`DrawCurvedRZ`、`DrawCurvedBTZ`、`DrawCurvedLRZ` 并传入 `sonolus.ZIndex{Z1, Z2, Z3, Z4}`：先按 Z1 排序，相等时依次比较 Z2、Z3、Z4；未设置的键为 0，与 Py `draw(quad, z=(z1, …))` 的补零规则一致。

Watch 模式中 Sonolus 只呈现 `PlayScheduled`、`PlayLoopedScheduled` 与 `StopLoopedScheduled`，`Play`、`PlayLooped` 与 `StopLooped` 会被 Runtime 忽略（Wiki：Watch Presentation System）。编译器与 Py 一样仍接受这些调用，Watch 音效应在 `preprocess` 中按时间调度。

资源与 Configuration 是引擎共享声明，应放在不带模式 build tag 的文件中。带 `play`、`watch`、`preview` 或 `tutorial` build tag 的文件用于对应模式的 archetype 与 callback。

四种模式的 frontend 都解析并校验完整资源声明，backend 按目标 EngineData 的字段选择输出：

| 模式 | 资源 |
|---|---|
| Play | skin、effect、particle、buckets |
| Watch | skin、effect、particle、buckets |
| Preview | skin |
| Tutorial | skin、effect、particle、instruction、instructionIcon |

资源 ID 由共享声明中的字段顺序确定。目标 EngineData 没有对应字段时，backend 不输出该类资源。

## Bucket

Bucket 有独立结构，不属于名称型资源：

```go
type BucketData struct {
	sonolus.BucketsResource

	Tap sonolus.Bucket
}

var Buckets = &BucketData{
	Tap: sonolus.JudgmentBucket(
		"#MILLISECONDS",
		sonolus.JudgmentBucketSprite(Skin.Note, 0, 0, 1, 1, 0),
	),
}
```

Bucket constructor 必须是 catalog 中的准确对象，参数必须能在声明阶段静态解释。

区间精灵来自数组时，主精灵和备用精灵都要用常量下标。判定结果中省略 `Bucket`、使用未赋值的 `Bucket` 或用 `sonolus.Zero` 得到其零值时，区间编号为 -1，不计入任何区间。要使用第一个区间，显式填写对应字段，如 `Bucket: Buckets.Tap`。调用 `Window` 或 `SetWindow` 前先选好区间。编译期能确定未赋值时会报错，运行时才知道的情况由调用方检查。

Play/Watch 的 preprocess 可通过强类型 window API 初始化 `LevelBucket`：

```go
window := sonolus.JudgmentWindows{
    Perfect: sonolus.NewRange(-50, 50),
    Great:   sonolus.NewRange(-100, 100),
    Good:    sonolus.NewRange(-150, 150),
}
Buckets.Tap.SetWindow(window)
current := Buckets.Tap.Window()
_ = current
```

每个 Bucket 按声明 ID 映射到六个连续 slot；`SetWindow` 只允许在 Play/Watch preprocess 写入，`Window` 在 Play/Watch 中读取同一布局。通常 bucket 使用毫秒单位，因此应把秒制输入判定窗口乘以 1000 后写入。

## Configuration

Configuration option 使用强类型静态构造器声明：

```go
type GameConfiguration struct {
	sonolus.Configuration

	Speed  float64
	Auto   bool
	Lane   int
	UI     sonolus.UIConfig
	Replay []string
}

var Config = GameConfiguration{
	Speed: sonolus.SliderOption(sonolus.SliderOptionConfig{
		Name: "Speed", Default: 1, Min: 0.5, Max: 2, Step: 0.1, Unit: "#TIMES",
	}),
	Auto: sonolus.ToggleOption(sonolus.ToggleOptionConfig{Name: "Auto"}),
	Lane: sonolus.SelectOption(sonolus.SelectOptionConfig{
		Name: "Lane", Default: 0, Values: []string{"4", "6", "8"},
	}),
	UI: sonolus.UIConfig{
		Scope:          "game",
		PrimaryMetric:  sonolus.UIMetricArcade,
		SecondaryMetric: sonolus.UIMetricLife,
	},
	Replay: []string{"Speed", "Lane"},
}
```

`UIConfig` 采用与 Py `UiConfig` 相同的声明默认值：省略的 metric、visibility、animation、judgment error style 与 placement 分别补为 `arcade`、`life`、`scale=1/alpha=1`、Py 默认 tween、`late` 和 `top`。Static tracer 会保留 struct literal 字段是否显式出现，因此 `UIVisibility{Scale: 0, Alpha: 0}` 仍是显式隐藏，而不是被默认值覆盖。

公开枚举完整覆盖 Sonolus wire schema：13 种 `UIMetric`（含 app 1.1.3 的 `time`）、`linear/none` 及九组曲线各四个方向（共 38 个 `UIEase`）、13 种 `UIJudgmentErrorStyle` 和 7 种 `UIJudgmentErrorPlacement`。Compiler 会在声明阶段拒绝未知字符串；最终 Configuration 可由 `sonolus-core-go` 严格反序列化。

九组曲线是 `Sine`、`Quad`、`Cubic`、`Quart`、`Quint`、`Expo`、`Circ`、`Back` 和 `Elastic`。调用 `sonolus.Ease` 时，方向和曲线须直接写常量。要按条件切换曲线，用 `if` 或 `switch` 选择调用。

规则：

- `float64`、`bool`、`int` 字段分别使用 `SliderOption`、`ToggleOption`、`SelectOption` 初始化。
- option metadata 使用对应的强类型 config；空 `Name` 默认使用 Go 字段名。
- `SelectOptionConfig.Default` 是 `Values` 的索引，values 必须是非空静态字符串列表。
- `sonolus.UIConfig` 字段自动作为 UI 配置识别，最多一个。
- `[]sonolus.OptionCategory` 字段自动作为 `optionCategories` 识别（app 1.1.4），最多一个；category 的 `Name` 唯一且非空，`Title` 非空。声明后每个 option 都必须在 config 的 `Category` 中引用已声明的分类；未声明分类时 option 不能设置 `Category`。
- `[]string` 字段自动作为 replay fallback 识别，最多一个；其值必须引用 option 的最终外部名称，禁止空值和重复。

## ROM

ROM 声明不是必需的。不需要读取 ROM 时建议不要声明；当源码没有 ROM 声明、没有提供 fallback，且优化后的 callback IR 不读取 ROM 时，compiler 不生成 `EngineRom`。

静态 ROM：

```go
var ROM = sonolus.ROMValues{1, 2, 3}
```

嵌入 ROM：

```go
import _ "embed"

//go:embed rom.bin
var ROM sonolus.ROMFile
```

Go 要求包含 `//go:embed` directive 的源文件导入 `embed`。这里没有直接使用 `embed.FS` 等包内标识符，所以使用空白导入；它只负责让 Go 接受并处理 directive，实际 ROM 变量仍使用 `sonolus.ROMFile` marker。

只允许一个 ROM 声明。`//go:embed` 支持带引号的路径、`all:` 和只含一个匹配文件的目录。指令与变量声明之间可有空行或单行注释。`ROMFile` 必须精确绑定一个文件，文件长度必须是 4 的倍数。用户 ROM 按 little-endian float32 保存；需要生成 ROM 时，backend 会在前面添加 NaN、`+Inf`、`-Inf` 三个固定值。动态索引的 binary32 精确常量表（见下文 package 数组）追加在用户 ROM（或 fallback ROM）之后，相同内容只放一次，按内容排序，因此布局与 callback 的降级顺序无关。显式的空 `ROMValues{}` 仍视为 ROM 声明并生成只含这三个固定值的 `EngineRom`。

## Archetype

标准 timing 声明除 `ArchetypeBPMChange`、`ArchetypeTimeScaleChange`、`ImportBeat`、`ImportBPM` 与 `ImportTimeScale` 外，还包括 `ArchetypeTimeScaleGroup`、`ImportTimeScaleSkip`、`ImportTimeScaleGroup`、`ImportTimeScaleEase` 和 `TimescaleEaseNone/Linear`。这些常量只提供准确的标准名称与数值，不改变普通 Archetype tag 的布局规则。

```go
type TapNote struct {
	play.Archetype      `archetype:"name=TapNote,hasInput=true"`
	play.CallbackOrders `archetype:"preprocess=-10,updateSequential=5"`

	Beat     float64          `archetype:"imported,name=#BEAT,default=0"`
	Data     float64          `archetype:"data"`
	Position sonolus.Vec2     `archetype:"memory"`
	Shared   float64          `archetype:"shared"`
	HitTime  float64          `archetype:"exported,name=hitTime"`
}
```

Storage：

| Tag | 含义 |
|---|---|
| `imported` | Entity Data import，可配置 `name` 和 `default` |
| `data` | 对应模式的 Entity Data storage |
| `memory` | 当前实体 memory |
| `shared` | archetype shared memory |
| `exported` | Play 的只写字段。省略 `name` 时用 Go 字段名，重命名字段会改变导出名 |

标签里的参数值会去掉首尾空白。参数名不能重复。`name=` 只用于 `imported` 或 `exported` 字段。`default=` 必须符合字段类型和取值范围。数值可写 `1e3`、`1_000`，不接受 `0x10`、NaN 或无穷大。`EntityRef[T]` 可以写 `default=-1`。导出字段只能写，按字段名赋值或把字段地址传给写入函数。复制实体时逐项复制其余字段。

固定记录、定长数组和 catalog 容器按 catalog layout 占用多个连续 slot。`VarArray`、`ArrayMap`、`ArraySet` 必须带编译期可确定的 capacity/backing。

Archetype 可将直接 interface 字段声明为 `shared`，用于保存跨 callback 和 `EntityRef.Get()` view 的封闭持久对象 identity。字段占两个连续 Entity Shared Memory slot：稳定 concrete-type tag 与持久 handle。Concrete alternatives 是当前模式可达用户 package 中实现该 interface 的 named pointer 类型，且必须可表示为 package semantic-memory pointer 或当前模式的 entity view，按完整类型名稳定排序，最多 256 个。Tag 同时决定 handle 的解释：package object 使用对应 semantic storage 的 `index + 1`，entity view 使用原始 entity index；复制 interface 会逐槽复制 tag 与 handle，不复制 concrete object。支持赋值、复制、`nil`、interface method dispatch、comma-ok type assertion 与 type switch。`imported`、`data`、`memory`、`exported` 以及嵌套 record/array 中的 interface 字段不受支持；这不会开放运行时堆分配、任意 concrete type 或通用跨 storage pointer。

`imported` 与 `exported` 字段按 runtime slot 展开外部名称：数组使用 `name[i]`，多槽 record 使用 `name.field`，单槽 record 折叠回 `name`。例如 `Position sonolus.Vec2` 且 `name=position` 会生成 `position.x`、`position.y`。多槽 imported 字段不能用单一 `default=`；展开后的名称在同一字段内部、当前类型及继承布局中都必须唯一。这与 Py 的 `_flat_keys_` 规则一致，也同时决定 `list` 输出和 Development Level 字段校验。

Archetype 支持一个直接匿名嵌入的基类，例如匿名字段 `Base` 使用 `archetype:"base"` tag。基类必须在当前模式中声明；字段按 storage 分区成为派生布局前缀，callback method、order 与 runtime 类型关系沿单继承链继承，派生直接方法和显式 order 会覆盖基类。

派生类型也必须直接嵌入当前模式的 `Archetype`。嵌入的基类需要标明 `archetype:"base"`。带存储标签的 mixin 必须按值嵌入。类型别名和原名指同一个 mixin，不能各嵌入一次。泛型 mixin 的回调放到具体实体上，回调内可调用 mixin 的普通方法。

无 Sonolus declaration marker 的普通具名 struct 可不带 tag 匿名嵌入 Archetype，作为 structural mixin 复用字段与 callback：

```go
// package shared
type BasicNote struct {
    Beat float64 `archetype:"imported,name=#BEAT"`
    Time float64 `archetype:"data"`
}

func (note *BasicNote) Preprocess() {
    note.Time = note.Beat
}

// package main
type TapNote struct {
    play.Archetype `archetype:"name=TapNote,hasInput=true"`
    shared.BasicNote
}
```

structural mixin 按匿名嵌入位置递归、深度优先展开其中带 storage tag 的字段，promoted callback 在每个使用它的具体 Archetype 和模式中分别校验与 lowering；未带 storage tag 的普通字段不进入 runtime layout：写入它或直接读取它都会报编译错误，整体复制后或经指针读到的是零值；tag 要写在字段自己身上，写在匿名嵌入的 struct 上不算。mixin 和基类同时也是普通的值：可以整体读写、取地址、传给函数，也可以在别处当普通 struct 使用。同一个 mixin 可被不同 Archetype 或不同模式复用，但同一具体 Archetype 中不得经多条嵌入路径重复出现。mixin 不进入 Archetype declaration 或 MRO，不取得 runtime ID/key，不继承 callback order，也不能作为 `EntityRef[T]`、`CurrentEntityRef[T]`、`ArchetypeID[T]` 或 `ArchetypeKey[T]` 的 Archetype 目标。需要这些 runtime 类型关系时仍应使用当前模式的 `archetype:"base"` 单继承。

只作为字段/callback 模板而不进入 EngineData 的基类使用 `archetype:"abstract"`：

```go
type BaseNote struct {
    play.Archetype `archetype:"abstract"`
    Beat float64 `archetype:"imported,name=#BEAT"`
}

type TapNote struct {
    BaseNote `archetype:"base"`
    play.Archetype `archetype:"name=TapNote,hasInput=true"`
}
```

abstract archetype 不得声明 runtime name 或 `hasInput`，不会出现在 EngineData、`list` schema 或 Development Level 契约中，但可作为 `EntityRef[T]` 的静态目标；non-strict match 与 checked `Get` 接受任意具体派生类型，strict match 永远不把 abstract base 当作实际 runtime archetype。abstract archetype 不能被 `Spawn`。

`play.Spawn` 和 `watch.Spawn` 只向新实体传递 `memory` 字段。字面量里填写的 `data`、`imported`、`shared` 字段不会传过去，也不会因此报错。

具体 Archetype 可在 marker 中声明有限数值 key，例如 `archetype:"name=TapNote,key=1"`。未声明时 key 为 `-1`，派生类型默认继承基类 key。`play/watch/preview.Entity.Key()` 返回当前 callback 所属具体 Archetype 的 key；`EntityRef[T].Key()` 根据引用实体的实际 runtime archetype 返回 key，即使 `T` 是 abstract base 或 `AnyArchetype`；编号无效（为负或超出最后一个实体）时返回 `-1`。这与 Py 的 entity key 语义一致，不要求调用方枚举 runtime archetype ID。

`sonolus.EntityRef[T].Get()` 返回目标 Archetype 的类型化 runtime view。`GetUnchecked` 跳过引用检查；`EntityRefAs`、`EntityRefMatches` 与 `EntityRefGetAs` 支持 `AnyArchetype` 和继承关系下的静态转换、strict/non-strict 匹配与访问。有效编号对 `AnyArchetype` 总是匹配，与 `strict` 无关。实体编号须为整数；编号无效（为负或超出最后一个实体）时，`EntityRefMatches`（含 `AnyArchetype`）为 `false`，启用 runtime checks 时 `Get`/`EntityRefGetAs` 终止 callback。返回 entity view 的 helper 可用 `nil` 表示缺失目标；调用方可判 nil、复制或重新赋 nil，非 nil view 继续保留目标 archetype descriptor 与动态实体 index。

Archetype callback 内可使用 `play.CurrentEntityRef[T]()`、`watch.CurrentEntityRef[T]()` 或 `preview.CurrentEntityRef[T]()` 获取当前实体引用。`T` 必须是当前具体 Archetype、其 MRO 中的基类或 `sonolus.AnyArchetype`；这对应 Py 的 `self.ref()`，无需手工读取 `Entity.Info().Index` 后构造引用。

Play、Watch 与 Preview 可使用对应模式的 `ArchetypeID[T]()` 与 `ArchetypeKey[T]()` 取得具体 Archetype 的编译期 runtime ID 和 key；未声明 key 时返回 `-1`。`T` 必须是当前模式中非 abstract 的准确声明；这些值适合在 Stage 等全局实体中一次性初始化 archetype score/life 等按 ID 排列的 runtime 表。abstract base 没有单一 runtime ID/key，因此稳定拒绝。这是 Go 对 Py “将 archetype class 作为静态值传入 helper”的类型安全替代。

逐实体的生命增量与分数倍率对应 Py 的 `entity_life` 与 `entity_score_multiplier`：Play 与 Watch 的 `Entity.Life()`/`SetLife(LifeValues)`、`Entity.ScoreMultiplier()`/`SetScoreMultiplier(x)` 读写当前实体的 Entity Life / Entity Score 块，`LifeAt(index)`、`SetLifeAt(index, v)`、`ScoreMultiplierAt(index)`、`SetScoreMultiplierAt(index, x)` 按实体 index 读写对应数组块。与 Sonolus 块权限一致，写入只允许在 `preprocess`，读取在所有 callback 可用；它们与 `Life.SetArchetype`、`Score.SetArchetype` 的 archetype 级数值相加。

视图允许读取 `imported`、`data` 与 `shared` 字段，并在对应回调允许时写入 `data` 或 `shared`。不能访问其他实体的 `memory`、`exported` 或无存储标签字段，也不能对视图的存储字段取地址。内嵌基类的访问方式见[支持的 Go 子集](#支持的-go-子集)。

- `Get()` 的结果可由辅助函数返回、存进局部结构体、定长数组或容器，也可直接赋给局部接口变量。带类型的空视图装入接口后，接口本身不等于 `nil`。不能显式转换成接口，也不能把含视图的结构体或数组装入接口。
- 实体、关卡内存、关卡数据和包级变量不能直接存储视图，结构体字段和数组元素也一样。要跨回调保存引用，存 `EntityRef[T]`，使用时再调用 `Get()`。持久接口已有的存储条件见[关卡存储](#level-memory-与-level-data)。
- 当前实体和它的基类视图另受[规则 12](#不支持的写法和替代)限制。需要存储或比较当前实体时，先取得 `CurrentEntityRef[T]()`。

## Replay Streams

Play 与 Watch 可用同构的 `StreamResource` singleton 声明强类型 replay streams。typed stream ID 从 1 开始；`Stream[T]` 按 `T` 的 slot 数占用连续 ID，定长数组继续连续展开。`StreamData[T]` 始终只占一个 ID，Play 使用 `Set(value)` 将各 slot 写入整数 key 并补齐半整数 sentinel，Watch 使用 `Get()` 从同一 backing stream 的 slot key 读取完整值。

`Stream[T]` 在 Play 使用 `Set`，在 Watch 使用 `Has`、`Get`、前后 key/value 查询，以及正序、倒序和 previous-frame iterator。Play/Watch 声明必须逐字段一致。存在 typed stream 声明时，低层 `play.Streams`/`watch.Streams` 的常量 ID 不得落入其保留区；动态 ID 无法证明不冲突，因此会被拒绝。

将有类型的流声明放在带 `//go:build play || watch` 的文件里。实体和关卡存储中的 `Stream[T]` 要求 `T` 至少占一格，`StreamData[T]` 要求恰好一格。流字段可由关卡导入、构造时填写或随整个 mixin 赋值。编译器没有找到任何赋值时会拒绝调用，请确保每条实际使用路径都先赋值。

不占格的流不能作为通过变量下标读取的可变参数元素。资源数组长度为零或没有传入可变实参时，执行到这种下标读取会终止回调。

## Level Memory 与 Level Data

跨 Archetype 或全局 callback 的结构化状态使用 `LevelMemoryResource` 与 `LevelDataResource`：

```go
type InputMemoryData struct {
    sonolus.LevelMemoryResource
    ClaimedTouches sonolus.ArraySet[float64]
}

var InputMemory = InputMemoryData{
    ClaimedTouches: sonolus.NewArraySet[float64](16),
}

type ComputedLayoutData struct {
    sonolus.LevelDataResource
    LastTime float64
    Points   [4]sonolus.Vec2
}

var ComputedLayout = ComputedLayoutData{}
```


每个内存块各有 4,096 格，关卡内存和关卡数据分别计算。同一块要合计所有声明、分配到该块的包级对象和初始化标志。超限时按报错中的块名和格数缩小数组或对象池。这里的额度与每个回调的 [Temporary Memory](performance.md#temporary-memory) 分开计算。

marker 必须直接以 value 形式嵌入 named struct；每个声明类型必须对应恰好一个具有显式静态 initializer 的 package singleton。一个模式可以声明多个 memory/data singleton；Compiler 按 package path、类型名和字段顺序在对应 runtime block 中连续分配，不需要手工维护 offset。普通字段必须保持零初始化；`VarArray`、`ArrayMap` 与 `ArraySet` 字段使用准确的 `New*` 构造器声明静态 capacity，运行时初始内容仍为空。

`LevelMemoryResource` 在 Play、Watch、Tutorial 可用，分别映射 `LevelMemory`、`LevelMemory`、`TutorialMemory`。Play 只允许 `Preprocess`、`UpdateSequential`、`Touch` 写入；Watch 只允许 `Preprocess`、`UpdateSequential` 写入；Tutorial 的三个全局 callback 均可写。

`LevelDataResource` 在四种模式均可用，分别映射 Play/Watch `LevelData`、`PreviewData` 与 `TutorialData`。所有模式都只允许 `Preprocess` 写入，其他 callback 为只读，因此 Standard 优化可安全提升和合并只读 load。

字段可递归包含普通 record、定长数组与 `VarArray`、`ArrayMap`、`ArraySet`。嵌套 container 仍必须在 singleton initializer 中使用准确的 `New*` 构造器；定长数组的每个元素必须具有相同 capacity/layout，因此常量和动态索引都能映射到稳定 backing。整个结构不会复制到 Temporary Memory，selector 与每层数组索引直接派生 semantic memory place，并分别保留边界检查。

Level global 还可以包含 pointer 与 interface 字段，用于编译期有限、固定封闭对象图的跨 callback 身份。两者必须以 `nil` 零值初始化，并只能在当前 callback 对该 semantic memory block 具有写权限时赋值。Pointer 使用 `0 = nil`、`index + 1 = 同一 storage 内地址` 的持久 handle；因此只能保存同一 `LevelMemory`/`LevelData` block 中 level-global 字段的地址或 `nil`，支持比较、解引用、pointer receiver、helper 参数/返回，以及嵌套 record 中引用字段的写回。被引用类型可以继续包含普通 record、定长数组、pointer 与 interface，但不能包含需要实例 initializer 决定 capacity/backing 的 catalog container。

持久 interface 使用 `0 = nil` 的 concrete-type tag 和一个持久 handle。Concrete alternatives 是当前模式可达用户 package 中实现该 interface 的 named pointer 类型，且必须可表示为同一 semantic storage 中的 package object pointer 或当前模式的 entity view，按完整类型名稳定排序，最多 256 个。Package object payload 的 handle 是 `index + 1`；entity-view payload 的 handle 是 entity index，字段加载到 callback-local interface 后继续保留同一 tag、实体 identity 与 alias。Interface method dispatch、`nil` 比较、comma-ok type assertion 与 type switch 都从持久 tag 去虚拟化。它不开放通用 runtime interface、动态 concrete-type 装载、Temporary Memory 逃逸或运行时堆分配。

低层 `play.LevelMemory/LevelData`、`watch.LevelMemory/LevelData`、`preview.LevelData` 与 `tutorial.LevelMemory/LevelData` 的 `Get/Set` 仍作为显式 offset escape hatch；其写权限与结构化 marker 完全一致。Tutorial 原有的 `TutorialMemory`/`TutorialData` 名称也映射同一 block。除非需要与外部固定 offset 协议交互，优先使用结构化声明。

## 数值与几何值

`Vec2`、`Rect`、`Quad`、`Transform2D` 与 `InvertibleTransform2D` 提供固定 slot 的几何运算；调用会直接 lower 为纯 Runtime 表达式，不创建运行时 Go 对象。`RectFromCenter`、`RectFromMargin`、vector scale、scale/rotate about center、expand/shrink 对应 Py 的常用 Quad/Rect helper。

`Transform2D` 是九槽二维齐次矩阵，不是六槽 affine 简写。`IdentityTransform2D` 创建单位矩阵；除 translate、scale、rotate 与 compose 外，还支持 shear、simple/full perspective、inverse perspective、normalize，以及带透视除法的 vector/quad transform。九个槽映射到 Sonolus 4×4 Skin/Particle Transform 的 `0,1,3,4,5,7,12,13,15` 偏移。`PerspectiveApproach` 提供与 Py 相同的透视正确 approach progress。

`InvertibleTransform2D` 同时维护 forward 与 inverse 矩阵，提供相同的可逆变换链和正反向 vector/quad transform。Play、Watch 与 Tutorial 提供 `SkinTransform`、`ParticleTransform`；Preview 提供 `SkinTransform`。写入权限遵循各模式 runtime transform block：Preview 仅 preprocess，Play/Watch 与对应 LevelMemory 写阶段一致。

共享 helper 可使用 `IsPlay`、`IsWatch`、`IsPreview`、`IsTutorial` 与 `IsPreprocessing`。这些调用在 frontend 中直接专门化为编译期常量，不读取 runtime mode tag，也不会在最终 EngineData 中留下动态分支。

`sonolus.Range` 是两槽闭区间，对应 Py 的 `Interval` 能力。除 `Min`/`Max` 字段外，可使用 `Length`、`IsEmpty`、`Mid`、标量或区间包含检查、`Add/Sub/Mul/Div`、`Intersect`、`Shrink/Expand`、`Lerp/Unlerp` 及其 clamped 形式和 `Clamp`。Go 不支持用户自定义运算符，因此 Py 的 `interval + value`、`value in interval` 分别写为 `interval.Add(value)`、`interval.Contains(value)`。

`sonolus.Ease` 使用编译期常量 direction 与 curve 选择完整的 In、Out、InOut、OutIn easing RuntimeFunction；`Linstep`、`Smoothstep`、`Smootherstep`、`StepStart` 与 `StepEnd` 对应 Py easing 模块的静态数值 helper。标量 `Lerp`、`Unlerp`、`Remap` 均同时提供 clamped 形式；Py 接受任意 ArrayLike 的 `interp` 不直接复制，Go 引擎使用固定数组或显式分段 helper 表达相同算法。

`UnitVec2(angle)` 构造单位方向向量，`Vec2.Lerp` 与 `Vec2.LerpClamped` 提供 Py 泛型 lerp 在 Go 几何类型上的强类型对应。

四种模式的 `Time` facade 均完整暴露 `BeatToBPM`、`BeatToTime`、`BeatToStartingBeat`、`BeatToStartingTime`、`TimeToScaledTime`、`TimeToStartingScaledTime`、`TimeToStartingTime` 与 `TimeToTimeScale`。Play、Watch 与 Tutorial 还提供当前帧时间读取，Watch 额外提供 `Skip`。业务引擎优先使用这些接口，`sonolus/native` 只保留给没有高层语义包装的显式 Runtime escape hatch。

`native.Get`、`GetPointed`、`GetShifted` 与栈读取按源码求值时刻取得值；它们没有写入副作用，但不是结果恒定的纯函数。写入前保存的局部变量继续保留旧快照，写入后的新调用必须重新读取；O0/O1/O2 都保持此语义。`native.IncrementPre/DecrementPre` 返回修改前的值，`IncrementPost/DecrementPost` 返回修改后的值，这是 Sonolus 节点名称的约定。

## Callback

Archetype 回调需要指针接收者。方法只有在名称与下表 callback 签名同时匹配时才绑定到 EngineData；同名但签名不同的方法保留为普通可内联 receiver method：

| 模式 | Callback | 返回值 |
|---|---|---|
| Play | `Preprocess`、`Initialize`、`UpdateSequential`、`Touch`、`UpdateParallel`、`Terminate` | 无 |
| Play | `SpawnOrder` | `float64` |
| Play | `ShouldSpawn` | `bool` |
| Watch | `Preprocess`、`Initialize`、`UpdateSequential`、`UpdateParallel`、`Terminate` | 无 |
| Watch | `SpawnTime`、`DespawnTime` | `float64` |
| Preview | `Preprocess`、`Render` | 无 |

`CallbackOrders` 中的 key 使用 lower camel callback 名，并显式声明对应方法具有 callback 意图；因此 ordered 方法即使签名不匹配也会稳定报错。不存在对应方法、未知 callback 或重复 marker 同样报错。

把 `CallbackOrders` 直接嵌入实体，不能藏在 mixin 中。每项写当前模式的回调名和一个十进制整数，例如 `preprocess=-10`。同一个键只能出现一次。

全局 callback：

- Watch：嵌入 `watch.GlobalCallbacks` 后可选 `func UpdateSpawn() float64`。
- Tutorial：嵌入 `tutorial.GlobalCallbacks` 后可选 `func Preprocess()`、`Navigate()`、`Update()`。

全局回调写成包级函数，并为该模式声明嵌入 `GlobalCallbacks` 的单例。不能用函数变量或标记类型的方法代替。两个模式的标记同时声明时，各模式只使用自己的入口。

有返回值的 Archetype callback 与全局 callback 也可以给返回值命名，支持裸 `return` 和在 `defer` 中修改返回值。

## 支持的 Go 子集

支持：

- 常量、局部变量、短声明、普通/复合/多重赋值、自增自减。
- 标量、已登记 struct 和定长数组复合值，字段访问和数组索引。
- 位运算仅支持编译期常量。运行时也不能使用复合位运算赋值，包括 `&=`、`|=`、`^=`、`<<=`、`>>=`、`&^=`。可改用编译期常量或适合该数值范围的算术运算。
- 算术、比较、逻辑短路、显式数值转换，以及 `go/types` 可证明的 bool/int/float constant builtin 结果（例如 `len("static")`）；这不会开放 runtime string。
- 支持 `if/else`、三段式与条件 `for`、expression/type `switch`、`fallthrough`、`goto`、带标签或无标签的 `break` / `continue` 和 `return`。使用 `goto` 的函数及其内嵌闭包（包括仅内嵌闭包内含 `goto` 的外层函数）不能做类型断言、type switch，也不能重新赋值指针、接口、容器、函数或含这些值的 struct 和数组。实体视图可以重新赋值。跳转仍须满足 Go 对作用域和变量声明的要求。
- 单次注册的 `defer`，包括 runtime 分支中的 defer、参数立即求值、闭包引用捕获、命名返回值修改与 LIFO 执行。`defer` 只在函数或 callback 正常返回时执行；因 `Terminate`、运行时检查失败、整数除零或解引用空指针、空视图等提前终止整个 callback 时，已注册的 `defer` 不会执行。循环中的 defer 或与 `goto` 共存的 defer 可能重复注册，需要 Sonolus 不具备的 runtime defer stack，因此稳定拒绝。
- `range` 整数（含 `int`、`int64` 及底层为它们的命名类型，循环变量保留原类型）、定长数组、定长数组指针、静态 variadic 参数和 catalog 容器。与 Go 一致，数组值在进入 value iteration 前复制快照；数组指针表达式只求值一次并从原 backing 实时读取；用 `=` 接收时先算好左边各个位置，再开始写入。遍历定长数组或定长数组指针时，若完全不写第二个变量且表达式中不含函数调用（类型转换和结果为常量的调用除外），只从类型取长度、不对表达式求值，因此 nil 数组指针、空结构体指针或空实体视图的定长数组字段都不会触发解引用终止；写了第二个变量（含 `_`）或表达式含函数调用时仍对表达式求值，其中遍历 `nil` 定长数组指针仅在第二个变量不是 `_` 且数组长度大于 0（确实读取元素）时才触发解引用终止。`len`/`cap` 同样接受定长数组指针并直接返回静态长度。
- 不在关卡内存、实体等存储里的数组，即局部变量、literal、函数返回值、package 常量表、variadic 参数和指向局部数组的指针，`range` 时与 sonolus.js 一样按元素逐个展开循环体：下标和常量元素在每一份里都是编译期常量，每个元素也有自己的循环变量。展开没有长度上限，编译产物随元素个数变大；`-O 0` 不复用各份循环体的临时存储，元素较多时可能超出临时内存上限而编译失败，`-O 1` 和 `-O 2` 会复用；数组较长又不需要这些常量时，写成 `for i := range len(values)` 再按下标读取，就仍是一个运行时循环。存储里的数组、容器和整数的 `range` 一直是运行时循环。
- Go 1.25 range-over-func 的 0/1/2 value yield、`break`、`continue`、`goto` 和外层 `return`；离开循环时与 Go 一致，先执行迭代函数余下的代码和 `defer`，再返回或跳转；迭代函数可以来自其他 package，也可以嵌套遍历同一个迭代函数；接收的变量可以比 yield 的值少。
- `play.Touches.Values()` 与 `play.Touches.Items()` 提供当前 frame touch 集合的 value/index-value iterator；进入 iterator 时冻结 touch count，每个 Touch 从原 RuntimeTouch backing 读取。低层 `Count/Get` 保留为显式索引访问。
- 时间 facade 与 Py 的模式语义一致：Play、Watch、Tutorial 都提供 `Now`、`Delta`、`Scaled`、`Previous` 与 `OffsetAdjusted`；Tutorial 的 `Scaled`、`OffsetAdjusted` 等于 `Now`，`Previous` 为 `Now-Delta`。Preview 只提供谱面 timing 转换，不伪造 runtime frame 时间。
- 支持跨用户包 helper、具体方法、经外层 struct 调用嵌入的方法、泛型实例、立即调用闭包、命名返回值、多返回值和裸 `return`。泛型按每次调用实际代入的类型检查，`[N]T`、`struct{ V T }`、`*T` 和泛型命名类型都使用实例化后的布局。容器和实体视图作返回值时省略结果名。
- 支持返回闭包、具体类型的 method value、通过 `T.M(x)`、`(*T).M(p)`、`I.M(i)` 等 method expression 调用方法、包级不可变函数值及有限的运行时目标选择。方法表达式可以先存进变量再调用，例如 `f := I.Next` 后调用 `f(i)`，或 `f := T.Next` 后调用 `f(x)`。显式接收者只求值一次。返回指针、接口、容器、实体视图、函数或含这些值的 struct 和数组的函数，只能直接调用、作为实参传递，或在声明时存入此后不再赋值的变量。函数变量、参数和返回值可以为 `nil`，也可以和 `nil` 比较。在所有检查等级下，调用 `nil` 函数都会终止 callback，`notify` 额外给出诊断。递归最多 255 层，每个 callback 最多展开 65,536 次函数和闭包调用。值接收者操作自己的副本，方法值在取得时保存接收者。用空指针调用值接收者方法，取值时就会终止回调。
- 一维固定 `[N]func(...) ...` 数组的 literal、零值、值复制、动态索引、元素重赋值、value range、helper 参数与返回。每个元素保存有限 target tag；数组赋值和 value range 复制当时目标，后续修改不会反向影响快照。具有静态 initializer 的 package 数组可作为不可变函数表使用，对应 pydori 的 `PHASES` 等 module-level callable tuple；callback 内不得修改其元素或整体值。
- 普通 package scalar、record 与定长数组同样要求 pure static initializer，并在 callback 中保持不可变。常量索引直接选择对应 slot。动态索引带边界检查，按元素值选择 lowering：等差的单槽常量表降为 `first + index·step`；其余全部为常量且每个值都能被 binary32 精确表示的数组（含多槽元素与不可寻址的数组字面量）与 sonolus.py 一样放入 `EngineRom`，每个访问点只生成一次 ROM 读取；不能被 binary32 精确表示的表保持精确值，生成只物化所选元素的有限 switch。三者都不为每次访问复制完整 package array backing。
- 回调可以取得包级普通变量或表元素的地址用于读取和比较。通过指针、方法或闭包写入同样会报错。指针曾指向包级变量时，编译器须能确定写入前已改指别处。两次判断相同的运行时条件也可能被拒绝。需要修改时先复制到局部变量，跨回调共享可变状态时使用[关卡存储](#level-memory-与-level-data)。
- 支持 callback 内的非逃逸 `new(T)` 与带初值的 `new(expr)`（先对 `expr` 求值再存入新对象）、指针别名、判空、比较、传参、返回、有限目标之间改指，以及通过指针读写 struct 字段和数组元素。可以指向普通值、struct 和定长数组，含指针或接口字段的 struct 和数组也可以，含实体视图的除外。局部 struct 和数组按值复制，指针字段保留原指向，比较时检查是否指向同一处。把当前实体直接传给 helper 后，helper 对其字段的写入作用于当前实体。解引用 `nil` 指针在所有检查等级下都终止 callback，`notify` 额外给出诊断。每个普通指针最多有 256 个候选目标。普通指针允许 Go 类型检查认可的 `(*T)(p)` 转换，定义新的指针类型另见[规则 2](#不支持的写法和替代)。指针元素的复合字面量要写出 `&T{…}`。
- Concrete `EntityRef.Get()` view 可保存在 callback-local nullable Archetype pointer：无初始化或显式 `nil` 的局部变量，以及局部 struct、定长数组和容器元素中的视图零值，都以空视图（entity index `-1`）初始化；可在 runtime 分支中接收同一 Archetype 的 view、重新赋值为 `nil`，并在合流后比较、访问字段或传给 helper。访问字段时若视图已为空，所有检查等级都会终止回调，`notify` 额外给出诊断。赋值右侧改空左侧视图的例外见[和 Go 的不同](#和-go-的不同)。该局部始终保持一个静态 Archetype target，不会退化为普通 pointer、Runtime heap object 或开放类型 entity handle。
- 在 `EntityRef.Get()` view 上选取内嵌的 Archetype 基类（`view.Base`）是保持实体绑定的向上转型：结果仍指向同一个实体，类型为基类，对应 sonolus.py 中把其他实体的实例当作基类传入函数。它只能被取地址（`&view.Base`，得到可传给 `*Base` helper 的 view）或继续选取字段（`view.Base.Field`）；字段访问照常按存储检查（`shared` 只在可写回调中可写，`memory` 不可访问）。复制（`b := view.Base`）或按值传参没有 view 表示，会在编译期拒绝。当前 Archetype 也内嵌该基类时同样按另一个实体处理。
- 普通函数的多个返回值可以包含普通值、单独的指针和单独的实体视图，例如 `(*Note, bool)`。指针和视图分别保留所指对象及 `nil` 状态。接口、容器、函数以及含引用的 struct 和数组只能单独返回。经接口调用的方法返回多个值时，每一项都必须是普通值。
- 静态 interface concrete type 传播、有限 concrete-type variant、helper 参数/返回、method devirtualization、type switch/type assertion，以及泛型实例中的同类静态分派。Interface 方法返回另一个 interface 时，callback-local result cell 合并各 concrete descriptor 与 bare `nil`；entity-view payload 继续保留 Archetype binding 和 entity index，因此可在调用端继续进行下一层 dispatch。对 `nil` interface（包括编译期已知恒为 `nil` 的 interface）调用方法与 nil pointer 解引用一致，在所有 runtime-check 等级终止 callback，`notify` 额外给出诊断。
- Static interface 可保存到 callback-local 普通 struct/定长数组字段，也可携带 `EntityRef.Get()` entity-view payload；aggregate 或 interface 复制会快照 concrete-type tag 与 payload descriptor。Pointer 与 entity-view concrete payload 都保留原对象身份，因此接口字段重绑不会改变既有副本，而接口方法对所选对象的修改继续通过原别名可见。interface 值之间，以及 interface 与具体类型的值或 `nil` 之间，都可以用 `==`、`!=`（含 `switch` 的 `case`）比较，具体类型相同且内容相等才算相等。
- package-scope `new(T)`、`new(expr)`（`expr` 的类型为 `T`）和 `&T{…}` 要求 `T` 是用户定义的命名类型，且对象图在编译期有限、固定。命名数值类型可用 `new(T)` 或 `new(expr)`，命名数组和 struct（包括泛型 struct 的实例）还可用 `&T{…}`。对象分配在当前模式的 semantic memory 中。同一指针可跨 callback 保持对象身份并通过 pointer receiver/helper 读写。Runtime block 的物理零值直接表示全零对象图；存在非零 scalar 或非 nil pointer/interface 初值时，Compiler 按稳定 storage/offset/name 顺序生成带内部完成 flag 的初始化 CFG，由首个实际执行的 preprocess 恰好提交一次，后续实体 preprocess 不会重置已经修改的对象。具有其他 callback 但未声明 preprocess 的具体 Archetype 会取得 order 0 的合成 preprocess；Tutorial 的 Navigate/Update 也采用同样规则。package object 写权限仍服从实际 block：Play 为 preprocess/updateSequential/touch，Watch 为 preprocess/updateSequential，Preview 仅 preprocess，Tutorial 为 preprocess/navigate/update。Watch `UpdateSpawn` 没有可保证的全局写入初始化阶段，因此只能读取全零初始 package object；引用需要 Runtime 初始化的对象会稳定拒绝。动态堆分配、动态长度数组、container backing 和循环对象图仍拒绝。
- 支持泛型函数值、闭包和命名函数类型转换，例如将签名匹配的函数转换成 `iter.Seq[T]`。泛型函数值和闭包保留创建时的类型实参。`min`、`max` 可接收一个或多个参数。支持 `sonolus.Zero[T]()` 和 `sonolus.SlotsOf[T]()`。`Zero` 和 `SlotsOf` 直接写在调用处。`sonolus.Zero[T]()` 对指针、实体视图和 interface 返回 `nil`，对含指针、实体视图或 interface 的 struct 和定长数组也返回零值。不能用 `Zero` 清空容器或创建函数、资源句柄，`Bucket` 的零值见 [Bucket](#bucket)。
- `VarArray` 支持 checked / unchecked 读写与追加、查询、删除、交换、重排、正向遍历（`Values`、`Items`）、反向值遍历（`ValuesReversed`）、稳定排序、原子 `Extend` 和稳定 min/max。`ArrayMap` 与 `ArraySet` 支持容量查询，`ArrayMap` 还提供 key、value 和 item 迭代器。删除元素后，其余元素保持原有顺序。元素、键和值都必须占用至少一个 slot。容器变量在声明时初始化，之后可以在有限个 backing 和 capacity 之间切换。复制容器会保留当时选中的 backing，通过副本修改元素也会影响原容器。容器可以作为参数、单个未命名返回值或 callback 局部 struct 的字段。对还没有赋值的容器调用方法，在所有 runtime-check 等级终止 callback，`notify` 额外发出诊断。
- `SortLinkedEntities` 与 `SortDoublyLinkedEntities` 使用稳定 bottom-up merge sort，仅重排链接。链表输入必须无环。

`VarArray.SortFunc` 按静态 capacity 选择算法：不超过 16 时使用插入排序，更大时使用原地稳定归并。归并通过二分切分和区间旋转完成，最坏比较次数为 O(n log n)、元素移动为 O(n log² n)，辅助索引栈为 O(log capacity)，不分配完整元素副本数组。比较函数可以是闭包、有名字的函数（含泛型函数实例）、方法值、方法表达式或有限目标选择出的函数值，应给出严格弱序；等价元素保留原顺序，比较调用次数与调用顺序不作为 API 契约。

静态可变参数支持 `len`、`cap`、索引、`range` 和向另一个可变参数 helper 转发。`f(values...)` 与调用方共用元素，指针和接口元素可以改指。数值、普通 struct、定长数组、函数、指针、接口和 `EntityRef[T]` 支持变量下标。实体视图及含视图的元素只能用常量下标或 `range`。容器、含容器的元素和函数数组只能用常量下标。遍历函数时，如需换函数，先把循环变量复制给另一个局部变量。

直接调用 `native`、`math` 函数时，可用 `...` 展开整个可变参数，或展开定长数组、数组指针、可变参数的常量切片。三下标切片的第三个界限也必须是常量。调用自写函数或存入变量的库函数时，只能转发整个可变参数。其他情况请逐个列出实参。

明确拒绝：

- 可逃逸或存储的通用 runtime interface 对象、反射、goroutine、channel，以及需要动态栈的重复 `defer`。
- 动态递归、重复递归状态、runtime-created closure、函数值逃逸到 aggregate/interface/storage。把结构体自身赋给它的接口字段受限。用嵌入的接口包装另一个实现仍然可用；持久存储里的接口字段按可能保存每一个实现它的类型处理。
- 在多重赋值、`range` 或可变参数的元素里给函数重新赋值，例如 `f, g = g, f`、`fs[0], fs[1] = fs[1], fs[0]`。函数只能用单独一条赋值语句，存进局部变量或局部定长数组的元素。
- 普通运行时 slice/map/string 操作和未登记 builtin。
- 无法枚举有限 backing/target 集合的动态容器或调用，以及容器 descriptor 向 runtime storage 的逃逸。
- `VarArray`、`ArrayMap`、`ArraySet` 的元素或 key 里含有 pointer、interface、函数或另一个容器。请改存值、数组下标或 `EntityRef`；`EntityRef.Get()` 得到的 view 保存的是实体编号，可以放进容器。
- 通过指针、接口、闭包、方法值、迭代器或可变参数使用前面某一轮的循环体内变量，而编译器不能确定它还没有被后面一轮覆盖。循环体内的变量和 `for` 语句声明的变量各轮共用一份存储（按元素展开的数组 `range` 除外），例如只在满足条件时保存 `&current`、循环结束后再用，或者一轮末尾保存、下一轮开头再用，都会报编译错误。循环体里调用的函数，它的参数也算循环体内的变量：`f = wrap(g)` 返回的闭包用到参数时，留到下一轮再用同样会报错，可以先在循环外写 `wrapped := wrap(g)`，循环里再写 `f = wrapped`。需要跨轮保留时，复制变量的值，或者把变量声明在循环外。能确定不会覆盖时可以这样写：每一轮都重新保存；保存后马上 `break`；循环条件检查局部变量里的标志或 `best == nil`。
- 关卡内存等持久存储里含有指向自身类型指针的结构体（例如 `type Item struct { Next *Item }`）。局部变量可以用这种结构体。
- callback-local pointer/container/interface descriptor 不能进入 package static、Archetype、replay 或其他未声明的跨 callback storage。LevelMemory/LevelData 的 pointer/interface 字段与 Archetype 的直接 `shared` interface 字段是持久例外：compiler 将 package object pointer lowering 为同一 semantic storage 内的稳定 handle，将 entity-view payload lowering 为 entity index，并与 concrete-type tag 一起保存；不会把 Go descriptor 或 Runtime 堆对象写入 EngineData。Catalog container descriptor 仍不能经 pointer/interface 逃逸。

## 不支持的写法和替代

这里的引用包括指针、接口、容器、函数和实体视图。对实际调用的函数，编译器也检查其中的闭包和运行时走不到的分支。泛型按代入后的类型判断。当前实体按调用时传入的对象判断。

| 编号 | 不支持的写法 | 替代写法 |
|---|---|---|
| 1 | 指向指针、接口、函数、函数数组、容器、实体视图，或含实体视图的 struct 和数组的指针 | 返回新值再赋回。需要通过指针修改时，用 struct 保存字段，视图改存 `EntityRef[T]`。 |
| 2 | `type Q *T` 定义新的指针类型。把实体视图或含视图的值显式转成接口。把容器、函数数组、含视图的 struct 或数组显式转成另一类型 | 写 `type Q = *T`。单个视图可用 `var x I = view`，含视图的值先把视图换成 `EntityRef[T]`。其他值保留原类型。 |
| 3 | 多返回值中有接口、容器、函数，或含引用的 struct、数组 | 将可放入 struct 的结果合在一起，单独返回。查找失败时可用 `nil` 指针或 `nil` 接口表示。 |
| 4 | 给容器或实体视图返回值命名 | 省略结果名，显式 `return v`。 |
| 5 | 容器变量先声明后赋值、在闭包中替换外层容器变量、用 `for v = range seq` 或 `for _, v = range a` 替换容器变量 | 声明时给值。让闭包返回容器，或替换 struct 字段。循环用 `for _, x := range a { v = x }`。普通赋值、交换和 `v, n := w, 1` 仍可用。 |
| 6 | 把返回引用或含引用值的函数放进函数数组、延后赋值、重新赋值或从另一个函数返回。经接口调用的方法返回函数或函数数组，或在多返回值中包含引用 | 用 `if` 或 `switch` 分别调用，或让接口方法返回一个非函数值。 |
| 7 | 取接口或类型参数接收者的方法值，例如 `f := i.Next`、`defer i.Close()`。接口字段、嵌入的接口和 `I(x)` 同样受限 | 直接调用，或写 `f := func() int { return i.Next() }`、`defer func() { i.Close() }()`。 |
| 8 | 把容器、含视图的 struct 或数组放入接口。用库类型或其提升方法满足带方法的接口，或用提升方法满足泛型约束。用库类型满足返回自身类型的泛型约束。把 struct 的值赋给它自己的接口字段，例如 `e.Shape = e`、`e.Shape = *p` | 用自己的 struct 包装并实现方法。视图改存 `EntityRef[T]`。嵌入接口可以包装其他类型，例如 `var s Shape = Logged{circle}`。多层包装时每层用不同的类型，`Logged{Logged{circle}}` 调用时按第 15 条报错。指针可以存进自己的接口字段，例如 `p.Shape = p`。 |
| 9 | 用变量下标访问可变参数中的容器、函数数组、视图或含容器或视图的值。遍历容器、含容器的值或函数数组组成的可变参数。遍历函数类型的可变参数时给循环变量重新赋值。把可变参数转成定长数组或数组指针 | 容器改用定长数组参数。视图用 `range`。换函数前先写 `g := f`。需要定长数组时逐个填入元素。 |
| 10 | 用 `struct{}`、`[0]T` 或只含零槽字段的类型作容器元素、`ArrayMap` 的值或键、关卡内存中的指针目标，或用变量下标读取这种类型的可变参数 | 用 `bool` 或数值。只需保存一组键时用 `ArraySet[K]`。 |
| 11 | 在关卡内存、关卡数据、实体字段或包级变量中保存实体视图，包括 struct 字段和数组元素 | 保存 `EntityRef[T]`，访问时调用 `Get()`。 |
| 12 | 将当前实体或其基类视图装入 struct、数组、容器或接口，作为可变参数、返回值，和其他视图比较，赋给已有变量，或给保存它的局部变量改指 | 直接使用、传给普通参数或赋给新变量。允许 `_ = n`、与 `nil` 比较。存储和比较用 `play.CurrentEntityRef[T]()` 等。访问自己的 `memory`、`exported` 字段时直接传 `n`，也可传普通 mixin 的指针 `&n.Timed`。 |
| 13 | Archetype callback 用值接收者 | 改成 `func (n *Note) UpdateSequential()`。普通方法仍可用值接收者。 |
| 14 | 在含 `goto` 的函数或其内嵌闭包中使用类型断言、type switch，或重新赋值指针、接口、容器、函数及含这些值的 struct 和数组（仅内嵌闭包中有 `goto` 时，外层函数同样受限） | 用带标签的 `break`、`continue`，或把相关逻辑拆到另一个函数。仅重新赋值数值、实体视图或普通值不受限。 |
| 15 | 递归实参或接收者不是编译期常量、含指针，停止条件不是最外层 `if` 中的单个比较，或泛型递归返回接口。相互递归也受限。经接口调用时，同一个类型套在自己里面也算递归 | 改用循环。递归经过闭包时，把逐步变化的参数显式传进闭包，不能只捕获外层变量。包装类型套自己时，里层换一个类型。类型实参不同的泛型函数和泛型类型不算同一个。递归不超过 255 层。每个 callback 的函数和闭包展开总数不超过 65,536，非递归调用也计入。 |
| 16 | 整体复制、赋值、传递或返回关卡内存和关卡数据对象，包括经指针整体写入、装入其他值和调用值接收者方法。声明含指针字段时取整个对象的地址或调用它的方法。整体复制关卡内存中带容器的 struct。向持久接口字段直接写入带类型的空指针 | 把要复制的普通数据放进字段，按字段读写。无指针字段时可用指针接收者方法。向关卡内存、关卡数据和 `shared` 的接口字段写空值时直接写 `nil`。 |
| 17 | 将 `play.Entity` 等模式接口、`play.Debug.Log` 等接口方法、`Zero[T]`、`ArchetypeID[T]`、`CurrentEntityRef[T]`、`Assert`、`Notify` 等库函数存入变量、传给函数或直接用于 `defer` | 在调用处直接写出，或用 `func() { play.Debug.Log(x) }` 包装。`sonolus.Lerp` 等计算函数仍可作为函数值使用。 |
| 18 | 将库迭代器作为函数调用，例如 `v.Values()(f)` 或先存入 `seq` 再调用 `seq(f)` | 可保存、传递和返回迭代器，最后用 `for x := range seq` 遍历。原样转发 `seq(yield)`、`v.Extend(w.Values())` 和自己写的迭代函数仍可用。 |
| 19 | 普通包级变量的初始值中调用非内置函数、算出无穷大或 NaN、比较接口和具体值，或变量类型含指向自身的指针。用无名类型、内置类型或库类型创建包级指针，取其他包级变量的地址，或写 `new(5)` | 使用常量表达式、静态复合值或 `len`、`cap`、`min`、`max` 等内置函数，运行时计算放在 `Preprocess` 中。给类型起名后用 `new(T)`，命名 struct 和数组也可用 `&T{…}`。对象内的指针和接口字段可以指向另一个包级对象。 |

## 标准库

`math` 支持 catalog 登记且可保持 Go 语义的常量及函数，例如 `Abs`、`Floor`、`Sin`、`Sinh`、`Atan2`、`Min`、`Max`、`Pow`、`Mod`。Runtime 没有平方根函数，`math.Sqrt(x)` 与 Py 的 `math.sqrt` 一样降为 `Power(x, 0.5)`（负数结果为 NaN，与 Go 一致）。`math/rand.Float64()` 映射到 Sonolus Runtime RNG，`rand.Intn(n)` 映射到 `[0,n)` 整数随机；把 `rand`、`math`（及 `native`）的函数存进变量、作为参数传递或放入函数数组再调用，与直接调用一样，`rand` 函数每次调用都重新抽取，丢弃返回值也会推进随机序列，不会被合并或提出循环；直接传入常量 `n <= 0` 在编译期报错，其余 `n <= 0` 在所有 runtime-check 等级终止 callback，`notify` 额外输出诊断。

Go 运算符与标准库遵循 Go 数值规则：`int(x)`、`int64(x)` 与整数 `/` 向零截断，`%` 和 `math.Mod` 使用 remainder，`math.Round` 的半数远离零。运行时 `int64` 与 `int` 使用相同的单槽 Sonolus number 表示，支持显式互转、算术与比较；这用于在 Runtime 精确整数范围内表达 int32 wrap 等有界中间计算，不承诺完整 64 位溢出语义。需要 Sonolus/Python modulo 或 JS `Math.round` 时分别显式调用 `native.Mod`、`native.Round`。其他固定宽度整数与 unsigned runtime 运算不属于 DSL；超出 Sonolus number 精确整数范围（−2⁵³ 到 2⁵³）的 Go overflow 行为不作承诺。

浮点表达式不承诺逐节点 binary32 舍入或客户端 binary64 中间精度；`-O 0` 也不是严格浮点模式。依赖固定舍入位置的误差补偿算法目前不属于已验证的精确算术能力，详见[优化器数值契约](optimization.md#目标与契约)。

## Runtime checks

`Assert` 遵循 Compiler runtime-check 等级，`Require` 始终检查，`StaticAssert` 必须在编译期成立。静态为 false 的 `Assert`/`Require`、编译时就知道会失败的单值类型断言、空指针解引用、对空接口或空函数的调用，以及 Go 类型检查允许的越界常量下标，在所有 runtime-check 等级都终止 callback，而不是编译错误；运行时才知道的下标越界和类型断言仍按 runtime-check 等级检查；`StaticAssert` 与 `Unreachable` 才用于要求编译期证明。`Terminate(message)` 可从任意内联 helper 终止当前 callback，`Notify(message)` 仅在 `notify` 等级发出诊断并继续执行。`RuntimeChecksEnabled()` 是当前编译选项的编译期常量，可用于裁剪仅在检查开启时需要的代码；`Unreachable(message)` 只允许位于被常量裁剪的不可达路径，任何实际 lowering 到的调用都会稳定报错。

| 检查等级 | 动态下标越界、无效实体引用或单值类型断言失败 |
|---|---|
| `none` | 省略可选检查，不保证回调终止或得到可用值。`Require`、整数除零和前述无条件终止情形仍然生效。 |
| `terminate` | 终止当前回调。 |
| `notify` | 通过 `DebugLog` 输出诊断码，触发 `DebugPause` 并终止当前回调。 |

诊断码在完整 Project 聚合后按 mode、global/archetype、callback、RPO/instruction、源码位置和 inline stack 稳定编号，并只保证在相同源码快照内稳定。诊断表保存在 `compiler.Artifacts.Diagnostics`，不进入 EngineData wire schema。

动态 `int`（含底层类型为 `int` 的 named type）除法和 remainder 会先物化除数，并始终执行非零 `Require` guard；`none` 与 `terminate` 失败时终止 callback，`notify` 额外发出稳定诊断。float 除零继续遵循 IEEE NaN/Inf。

调用 `Assert`、`Require` 或 `StaticAssert` 时分别给出条件和常量消息，不能直接传入一次调用返回的两个值。

## 和 Go 的不同

| 写法 | 注意事项 |
|---|---|
| 对同一变量读写 | `u + f()` 先读 `u`。如果 `f` 会改写它，局部变量的 `u += f()` 使用旧值，`Mem.X += f()` 可能使用调用后的值。需要确定顺序时，先把读取或调用结果存入局部变量。 |
| 赋值目标是空指针或越界下标 | 检查失败时，回调可能在右侧调用和前面目标的写入之前就终止。不要依赖出错前这些操作已经完成。 |
| 右侧调用改空左侧实体视图 | 左侧可能在调用前已判空，写入时不保证再次检查。先完成右侧调用，再检查视图并赋值。 |
| 赋值目标不占格 | 下标中的函数可能执行两次。先把下标保存到变量。 |
| 出错终止 | 整个回调提前终止时不执行已登记的 `defer`。必须完成的操作应放在可能终止的语句之前。 |
| 正负零 | 整数运算得到的零可能带负号，编译期计算的负零可能变成正零。两个负零相加也可能得到正零。不要依赖零的符号区分状态。 |
| 浮点常量 | `-O 2` 下，中间值只用一次时，`(x + 0.1) + 0.2` 里的常量可能合并。末位舍入可能变化，极端量级下误差可能更大。非整数中间值实际用两次以上时不跨它合并。详见[副作用与数值](optimization.md#副作用与数值)。 |
