# 编译器架构

## 总览

```text
package patterns
    -> source.LoadMode
    -> packages.Package
    -> frontend.Parser
    -> typed CFG IR
    -> optimize.Optimizer
    -> backend
    -> compiler.Artifacts
    -> build

development LevelFile declarations
    -> level loader (play/watch/preview)
    -> per-level archetype/import validation
    -> Sonolus dev server
```

根调度器是 `internal/compiler.Compiler`。CLI 只依赖该根包门面，不直接调用 frontend、IR 或 backend。CLI 测试不重复执行 compiler 集成链路，只覆盖参数、脚手架、缓存、目标命名和无编译服务边界。

仓库根目录下的 `godori/` 是实际四模式引擎 corpus；普通测试只证明同一组 Play、Watch、Preview、Tutorial 源码可由标准优化级成功编译，不重复承担 compiler 功能、优化级语义、Development Level 或 CLI dev server 测试。它最初参考 `sonolus.py@1040bc0dcc116efdbca05f144edec302e839bcd3` 的 pydori 设计，包含 Tap、Flick、Directional Flick、以 abstract note 和 `prev`/`next` 统一链表示的任意 anchor Hold、同时押宽 hitbox 切分、99999 实体容量的回放 stream 与分段 Hold 音效、组合 judgment bucket、动态管理 archetype、BPM/Timescale、projective stage transform、统一 layer z 规则、音符边界淡入淡出、周期 Flick 箭头、screen-space affine particle 校正、Preview 与 Tutorial，并使用结构化 level globals 复用公共状态布局。该版本号记录 Godori 的设计来源；当前编译器参考基线为 `sonolus.py@c45300d46ae53f659d71e0108216e39339434463`（v1.2.5）。

CLI 先通过 `compiler.DiscoverTargets` 将 package patterns 展开为稳定排序的 engine main package。未指定 `-o` 时，每个目标使用 module path 最后一段作为名称并由独立 Compiler 编译；产物固定写入 `dist/<name>`。

`mod init`、`work init` 与 `init` 不进入 Compiler 链路。`internal/scaffold` 将职责拆成 workspace 根、module 根和引擎 package 三层：`work init` 在当前项目根无覆盖地生成引用子 module 的 `go.work`，`mod init` 生成 `go.mod`、`go.sum`、`.gitignore` 与编辑器配置，`init` 在有效 module 中生成最小四模式 `package main`。`go.work.sum` 仍由 Go 按需维护。metadata-only 的 module 根可就地成为单引擎 package；已有共享目录或其他源码时只能在子目录创建引擎。向上遇到的第一组 module metadata 必须同时包含可解析的普通文件 `go.mod` 和 `go.sum`，不得跳过损坏或不完整的内层 module 去复用外层 module。生成过程不访问网络，依赖解析由用户随后执行的 `go mod tidy` 完成。

Development Level 集合是 `dev` 的独立输入，不进入 Compiler IR 或 `compiler.Artifacts`。`internal/level` 解析按变量名稳定排序的共享 embed 声明集合，要求 Play、Watch、Preview 看到相同声明，并逐关卡执行 schema 校验；`internal/devserver` 将成功的引擎与全部关卡作为一个原子快照装配到 `sonolus-server-go`，并使用内置 free-pack 资源提供完整开发路由。

Godori 的 checked-in `dev-level.json` 由示例内部的 `godori/levelgen` 和 `godori/internal/levelbuilder` 生成；这些实现不属于公开 API。生成与加载是两条独立路径：本地生成器负责构造，`internal/level` 仍以最终 JSON 和三模式声明契约为权威校验。

`list` 使用独立的 declaration-only frontend 路径读取 Play、Watch、Preview archetype 字段，不 lower callback。字段来源 Contract 同时供 Py 兼容 schema 投影和 Development Level 的逐模式 imports 校验使用。

## Compiler 快照

`Compiler` 在创建时固定 package patterns、优化等级和 fallback ROM。它是单一源码快照：

- `Compile(modes...)` 编译请求模式，重复模式去重。
- `CompileAll()` 按 Play、Watch、Preview、Tutorial 顺序请求全部模式。
- 已成功模式不会重新加载。
- 新增模式只有在 load、frontend、共享验证、优化和 backend 全部成功后才原子提交。
- 返回值是深拷贝，调用方修改不会污染缓存。
- `Stats()` 返回加载、frontend、优化、backend 与总耗时。
- `SourceFiles()` 返回成功快照涉及的 Go 和 embed 文件。

同一 Compiler 的并发调用通过互斥锁串行提交；不同模式的首次加载在内部并行执行。

## Source

`source.LoadMode` 为每个模式单独调用 `packages.Load`，设置 `-tags=<mode>`。这样模式文件可以定义相同 Go 名称而互不冲突。

加载规则：

- 只递归扫描用户 main module。
- `sonolus` 桩包是 catalog leaf，不扫描其 AST。
- 允许的标准库是 intrinsic leaf，不扫描其内部依赖。
- 禁止 dot import、非白名单标准库和第三方包。

`source.ASTTracer` 负责通用静态值追踪。静态可确定的直接函数调用表示为 symbolic call，但 tracer 不执行函数，也不判断该调用是否为合法 Sonolus intrinsic。资源、Configuration 和 ROM consumer 决定是否接受。

## Frontend

每种模式拥有独立 session，包括 `packages.Package`、FileSet、AST、`go/types` 对象图和 tracer。这些对象绝不跨模式比较。

Frontend 分为：

1. 扫描 directive、marker 和 singleton。
2. 收集并规范化静态资源。
3. 构建 archetype storage layout 和资源 ID lookup。
4. 校验 Configuration 与 ROM。
5. 识别 callback，并将 callback body lower 为强类型 CFG IR。

资源与 Configuration 位于无模式 build tag 的共享文件中。每个模式 session 都解析完整资源声明并建立稳定 ID lookup；backend 只将目标 EngineData schema 包含的资源类别写入产物。Archetype 与 callback 保持模式隔离。

`frontend.Parser.GetProject()` 比较所有已解析模式的 Configuration 和 ROM。Configuration 按规范化语义比较，ROM 按最终用户 float32 字节比较；声明变量名和文件路径不影响相等性。

可变的普通 runtime 值参数必须在内联函数体开始前按实例化后的类型建立并初始化 local；实参是常量不代表 Go 形参不可变。普通 helper、泛型和立即调用闭包使用相同规则，不可变参数继续保留常量专门化。CG-01 的旧实现直到首次赋值才建立存储，导致循环条件仍读取常量、循环体每轮重置初值，或未进入分支时读到未初始化的 local；这类错误必须在 frontend 修复，Minimal/Fast 不会自动恢复参数语义。

可变性扫描包含嵌套闭包对自由变量的读写与取址；按 `go/types.Object` 区分内外层同名变量。被闭包修改的外层参数和 callable 在捕获前建立共享变量单元，不能在闭包首次写入时才替换其私有 binding。Interface 则遵循值传递：实参求值时冻结 tag 与 payload，形参绑定建立独立的 interface 单元；重绑形参不修改调用者变量，具体 pointer/entity payload 仍指向原对象。

## Catalog

Catalog 是公开 Sonolus API 的唯一语义来源，记录：

- 包路径、对象名称、签名和类型 layout。
- 可用模式与 callback 阶段。
- effect、读写权限和 RuntimeFunction。
- receiver/参数展开及返回值重组。
- semantic memory storage 和资源 handle 规则。
- 静态声明专用、callback 可用或明确禁止分类。

Frontend 按准确 `go/types.Object` 查 catalog，不依赖 import alias 或源码文本猜测。

`LevelMemoryResource` 与 `LevelDataResource` 是 declaration-only marker。Frontend 按稳定声明顺序为每个模式的多个 singleton 分配共享 semantic memory layout，并为 nested record、定长数组、container、pointer 与有限 interface 建立路径化 layout tree；selector 与动态数组索引沿 descriptor 派生对应 `MemoryPlace`。容器字段只在 IR 中保留 size slot 和 backing descriptor，不把完整 backing 物化到 Temporary Memory。持久 pointer 使用同一 storage 内的 `index + 1` handle；有限 interface 使用稳定 concrete-type tag 加 handle，tag 将 payload 区分为 semantic-memory pointer（`index + 1`）或当前模式 entity view（entity index）。两者可跨 callback 恢复固定封闭对象图的身份和 dispatch，但不能指向 Temporary Memory、任意其他 storage 或含 catalog container backing 的对象。LevelData 的 preprocess-only 写权限同时供 IR validator 与 optimizer readonly oracle 使用。

package-scope 固定对象图复用同一 semantic-memory 机制，但初始化生命周期独立建模。Frontend 保留对象 identity lookup map，同时按 storage、allocation offset 与 Go name 建立唯一稳定的初始化顺序；全零图直接使用 Runtime block 零初值，非零 scalar 和非 nil pointer/interface 图则在对象池尾部分配内部完成 flag。每个可观察该模式 package 状态的 preprocess 入口先检查 flag，首个入口写完全部初值后最后提交 flag；缺少用户 preprocess 的 runtime Archetype 或 Tutorial globals 使用合成 preprocess。这样 Sonolus 逐实体 preprocessing 只触发一次 Go package 初态，不会让后续实体覆盖先前 callback 的修改。合成与用户 callback 都先生成 typed CFG 并通过 IR Validator；backend 仍只接收规范化 Project 和 final IR，不依赖 AST、`go/types` 或 packages。package object 的 place 权限与其实际 LevelMemory、PreviewData 或 TutorialMemory block 完全一致；Watch `UpdateSpawn` 对需要该写入初始化的对象在 frontend 稳定拒绝。

Callable、callback-local pointer、catalog container 与 static interface 的 runtime 分支合并统一表示为有限变体：一槽 Temporary Memory tag 加按源码首次出现排序的静态 alternatives。各 alternative 保留独立 callable 捕获环境与具体泛型 type substitution、pointer place set、container backing descriptor、aggregate identity 或 concrete interface payload；helper 参数/返回与 dispatch 只生成 CFG，不在最终 IR 中留下 Go 函数、pointer、container descriptor 或 interface 对象。Callback-local 普通 struct 与定长数组若包含 pointer/container/interface 字段，Frontend 会递归保留 aggregate descriptor；aggregate 赋值、值参数、返回与 value range 创建新的 tag cell 并重映射静态 alternatives，pointer receiver 则共享原 aggregate。动态数组索引保留冻结 index 和原数组路径，使字段重绑写回准确元素；aggregate pointer 以有限 identity alternatives 表示，解引用代理同样把字段写回当前目标；static interface payload 可继续携带这些 descriptor。因此同时保持 Go 的值快照、对象身份与别名语义。隐藏 descriptor 本身不能逃逸；Level global 的持久 pointer/interface 通过显式 handle/tag 编码重新构造 callback-local view。Callable cell 和一维固定 callable 数组在赋值、参数、返回与 value range 时复制当前 tag，而不是共享后续重绑；package callable 数组从静态 initializer 重建为不可变函数表。普通 package scalar、runtime record 与定长数组通过 ASTTracer 验证 pure static initializer，再按 runtime layout 重建不可变值；它们不占用长期 semantic memory。Static struct value 额外保留 literal 字段的显式性，使 Configuration 能在不吞掉显式零值的前提下应用 Py 默认 UI。Iterator 创建时冻结 descriptor tag，后续变量重绑不会改变既有 iterator 的目标。Entity view 在本地 aggregate 中同样只展开为一槽 entity index。Helper 或 interface 方法的 interface 返回值在调用端合并为新的 callback-local 有限变体：各 return 的 concrete descriptor（含 entity-view payload）与 bare `nil` 逐一并入同一 tag cell，`nil` 映射为 tag 空态，因此返回的 interface 可继续下一层 dispatch；对空态的 dispatch 与 nil pointer 解引用一致地以 runtime 终止处理，而静态恒为 `nil` 的 interface 结果在 dispatch 时仍是编译错误。单次注册的 defer 使用函数级 active cell 汇入统一 return block 并逆序内联；可能重复注册的 defer 不建立运行时栈。

当 helper 或立即调用闭包的 Go 多返回包含 aggregate pointer 时，Frontend 使用逐结果 `lowerValue` 向量穿过 inline return block 与多重赋值；每个结果独立保存 finite tag 和 alternatives。只有纯 runtime 值继续使用 tuple slot 展平，因此 descriptor 不会被误解释为 pointee layout，也不要求 IR、backend 或 Sonolus Runtime 提供原生 pointer/tuple 对象。

### 地址描述所有权与 CG-03

`lowerValue` 是编译期描述，不是运行时对象。普通 selector 与固定数组索引会对 `slots`、`places` 取子切片；binding、receiver 与 inline frame 之间传递这个值，也可能继续持有同一底层切片。允许这些只读视图共享，但派生转换不得替换其他持有者的切片元素。运行时指针别名与编译期描述所有权是两件事：隔离描述不能复制 pointee，也不能使通过指针的写入脱离原对象。

CG-03 在 `dev@ae30fc3` 的独立调查确认了以下因果链。官方 v2.3.15 的既有失败记录、本次未修复源码构建与本次源码候选分别记录身份；“升级后发现”不代表已经证明缺陷由该版本引入。

1. 集中 fixture `testdata/freezeaddress/model` 的 `State` 包含六个同型 `Number`，每个 `Number` 含两个数组元素及一个标量。`Exercise` 连续调用 `CopyPair(&Result, &Left, &Right)`、`CopyPair(&Left, &Result, &Right)`；helper 内继续访问父 receiver 的 `A`、`B`，并取得 `&s.B`。各字段使用不同整数，宿主 Go 与显式预期向量交叉确认。
2. 旧 `freezePointerValue` 为动态地址表达式生成 `pointer.index` local，然后原地替换子视图的 `places[i]` 与 `slots[i]`。于是父 receiver 持有的 `B` 地址也变成了 helper 内的临时 local。这里替换的是切片元素及 place 值中的 `Index`，没有原地修改嵌套的 `RuntimeCall.Args`。
3. helper 退出时，`endInlineLocalScope` 按显式返回结果保留逃逸 local；被意外污染的父描述不属于显式返回结果，相关 local 因而进入复用池。后续取址重用了这些 ID，却让父描述继续引用它们。问题起点是描述被越权改写，不能用全局禁止 local 复用掩盖。
4. 最小诊断构建中，第一次 `&s.B` 在 block 10 的指令 0–2 将地址 12、13、14 变成 local 12、13、14；第二次调用前，block 4 的指令 0–2 将 local 14、13、12 分别复用于地址 1、2、6。之后 block 28 指令 2 的 `B.Digits[i]` 写入以 local 12 为 base，实际写入 `Result.Digits[i]`；block 30 指令 0 的 `B.Exponent` 写入实际落在 `Left.Digits[1]`。最终 `Left.Exponent` 从明确预期 23 变成 22。该编号仅描述当次诊断构建，测试不固定编号。
5. `Builder.Store` 发射前，目标描述已经错误。Builder 将每个 place/expression 值分别存入 IR 指令；后续替换描述切片元素不会追溯改写已发射的 Store。原始 frontend IR 的地址检查与快照经真实 backend、`simexec` 执行得到的错误一致，不需要 Standard 专属优化才会触发。快照的 SSA 消除与分配只处理副本。

实际分数候选也重新完成同一链路的定位，而非引用历史补丁的通过声明：

- `exact/score.go:240` 的 `s.C.Compare(&s.B)` 将 B 的地址 297/329 改为 local 136/111；下一行 `s.C.Subtract(&s.B)` 再改为 local 105/38。父 receiver 与两个子视图的切片地址相同。
- `Divide` 返回后释放 105/38。`Score` 第 268 行求值 `&s.Result` 时，block 840 指令 1 将 local 38 改为 232；求值 `&s.Ratio` 时，指令 33 将 local 105 改为 165。
- `Multiply` 内的 `s.B.Copy(b)` 因而在 `Number.Copy` 第 23 行、block 1273 指令 0 发射以 local 105 为基址的数组写入；第 25 行、block 1270 指令 0 使用 local 38 写标量。
- 本轮未修复 Play EngineData 的 node 6411 实际为 `SetShifted(LevelMemory, 165+i, …)`，node 6419 为 `Set(LevelMemory, 232, …)`，应分别写 297+i、329。未修复场景执行在 node 7314 报断言码 279。诊断 overlay 构建与干净基线构建的 EnginePlayData 字节相同，排除了定位日志改变生成产物的影响。
- 修复后重新检查最终树，目标恢复为 297+i、329。数组复制仍按 32 元素原顺序写入，周围字段地址未通过业务侧补偿调整。节点编号变化不构成语义断言。

方案比较与选择：

| 所有权边界 | 结论 |
| --- | --- |
| selector／固定索引生成视图时复制 | 会使普通只读派生也复制，且仍须枚举其他共享来源；不是当前最窄边界 |
| `freezePointerValue` 构造独立输出 | 直接覆盖所有调用该转换的入口；首次真正替换动态地址前隔离 `places` 与 `slots`，保留静态路径及 IR 发射顺序；采用此方案 |
| binding／frame 边界统一复制 | 不能覆盖同一 frame 内的共享子视图，还会影响有意共享的 aggregate、pointer、container；不采用 |

控制变量验证表明，仅隔离 `slots` 仍会写错 `Left.Exponent`；仅隔离 `places` 可修复最初写入用例，但 `ReadDirect` 追加一次 helper 调用后读取 B 得到 `[23,22,21]`，而 Go 预期为 `[21,22,23]`。同时隔离两者才覆盖已确认的读写路径。无需深拷贝整个 `lowerValue` 或递归复制表达式树：本次冻结转换只替换 slice 元素及 place 值，所有嵌套表达式保留只读使用。修复不取消地址冻结，不改变求值次数，不复制运行时对象，也不调整优化 pass 或内存上限。

同文件切片元素写入的有界审计还确认：float-to-int 转换对 `l.expr` 返回值的 `slots[0]` 原地替换会污染 operand binding，使 `Conversion(1.75)` 的后续浮点读取从 1.75 变为 1。该同因位置改为构造新的单槽结果；回归明确比较 `[1.75,1]`。其他 lowering 写入点分别属于 `make`、`zeroValue`、新 local、动态索引元素或新 variadic backing 的初始化。`diagnostic.go` 对已完成 callback IR 的统一诊断码解析是另一个阶段的全树转换，不生成冻结临时地址，不纳入此修复。

集中语义回归覆盖 semantic memory、动态索引 local 与静态地址；独立／组合调用；数组与相邻标量；显式取址、pointer receiver、参数与指针返回；带副作用的索引求值、索引变化、receiver 重绑、别名写回、有限重复及分支进入／跳过。17 组输入分别在 Play/Watch × Minimal/Fast/Standard × none/terminate 执行，共 204 条，以宿主 Go 核对过的显式向量为准，逐槽比较，不用 Minimal 代替正确答案。最初动态 local 对照未失败：其共享 index 表达式与 semantic memory 的逐槽地址不同，不能据此推断共享改写安全。

实际候选复核使用字节未变的三份场景与既有 runner，在仓库外临时目录分别构建并执行 Play、ordinary Watch、Replay Watch × 三场景 × 三优化级，共 27 条。原 default/Minimal 的 264 个观察点保留，Fast 增加相同预期向量的 132 点。固定参考 golden、历史收据与生产源码不参与修改。这里的“源码修复通过”不代表已发布版本修复、Sirius 已采用新版本或设备／业务资格完成；正式版本采用、完整候选资格与设备验收仍是独立后续工作。

本轮验收通过集中矩阵、原候选 27 条执行、CG-01/CG-02 回归、固定 Py/JS 差分，以及 `go test -p=1 -count=1 ./...`、`go test -p=1 -race -count=1 ./...`、`go vet ./...`、`go build ./...`、Godori Standard 四模式 CLI `vet`。`gofmt -l .` 无输出，`git diff --check` 通过，Go 源码未引入旧编译链路引用；未新增独立测试脚本或 `*_test.go`，定位日志已从交付源码移除。

## IR

`internal/compiler/ir` 是与 Go frontend 解耦的强类型 CFG：

- Function 由显式 Block 组成。
- Terminator 为 Jump、Branch、Switch、Return 或 Unreachable。
- Value 带 DSL Type 和有序 scalar slots。
- Place 表示 virtual local、indexed local 或 semantic memory；嵌套动态 entity/array index 在 frontend 中规范化为可组合 affine address。`LocalPlace.Variable`（仅在 `Store.Place` 上有效）、`Jump.Exit` 与 `Branch.Kind`（`BranchNormal`/`BranchLoop`/`BranchGuard`，使用 `int` 以兼容 `callback_cache.go` 反射编码）承载前端可见性标记，并在 `FoldVisibleZeros` 末尾清除。
- RuntimeCall 保存 RuntimeFunction、参数顺序、返回 layout、effect 和轻量 SourcePos。

IR 不导入 AST、`go/token`、`go/types`、packages、frontend 或 catalog。

`ir.Builder` 负责 block/local 编号、load/store、RuntimeCall 和构建期检查。`ir.Validate` 接受优化中间形式；`ir.ValidateFinal` 要求 backend 可消费的已分配形式。

## Optimize

CFG 合并批量压缩非循环空块的转发链，并在一批单前驱块合并完成后统一规范化编号；保留循环与 Phi 的原有合并限制。ADCE 将 temporary place 编号为稠密 bitset，和 local allocation 共用 backward liveness 工作队列；只在 live-in 变化时重新调度前驱，迭代复用集合存储。Catalog 按 storage 预建写入者索引，readonly 查询不再重复扫描全部 symbol 或构造 key。

Optimizer 深拷贝每个 callback IR，并执行所选 pipeline。三档入口统一运行 `VisibleConstants` 与 `FoldVisibleZeros`（对齐 `sonolus.js-compiler@1.8.5` 的可见常量规则，末尾清除前端标记；升级 JS 基线时须重新核对），分配前统一运行 `SpillLateZeros`；后续 pass 不再折出 `-0` 或消去 `Add 0`。callback 使用不超过 `GOMAXPROCS` 的有界 worker pool 并行优化，结果与错误仍按稳定 job 顺序归并。分析缓存只存在于单次 Optimize 调用，不跨 callback 或并发共享；未声明契约的 pass 按保守策略清空缓存，CopyCoalesce clone 并重映射干涉图，后续只删除指令/CFG 的 pass 可保留该 over-approximation 供 Allocate 复用。若该保守图无法满足 4096 slots，Allocate 会基于当前最终 CFG 重算精确 liveness/interference 后重试；精确图仍超限才返回包含失败 local 的稳定错误。liveness 与 interference graph 使用固定宽度 bitset。LICM/CSE 只把 catalog 按 mode/callback 判定为 readonly 的 semantic memory 作为候选，RuntimeUI 等存在同阶段 setter 的 storage 保持屏障。详情见 [优化器](optimization.md)。

Temporary Memory 上限为 4096 slots。allocation 将 virtual local 重写为物理 Temporary Memory layout；backend 拒绝残留 SSA、Phi 或未分配 local。

`compiler.CallbackCache` 缓存优化后的独立 IR，可通过 `Options.CallbackCache` 在多个 Compiler 间共享；默认实例只在当前 Compiler 内复用。缓存身份包含模式、callback 阶段、优化等级、runtime-check 等级和完整 typed IR（含诊断编号、源码位置、layout、purity 与浮点位模式）。命中时深拷贝，不保存 AST、`go/types` 或 frontend declaration。优化及 backend 全部成功后原子发布新缓存代，只保留本次使用的条目；失败候选不写入共享缓存。每代最多 512 条，按编码后的 IR 总量限制为 32 MiB，此限额不是进程实际内存上限。`dev` 在各次新 Compiler 间共享该缓存，成功 handler 的原子替换契约保持不变；stats 单独报告 callback cache hits，与整份 artifacts 的 `Cached` 区分。

## Backend

Backend 只依赖规范化 `frontend.Project` 和 final-form IR，不依赖 AST、`go/types` 或 packages。

每个模式：

1. 验证 callback IR final form。
2. 将 semantic memory place 映射到模式 memory block。
3. 将 CFG finalization 为 Sonolus RuntimeFunction 控制流树。
4. 自底向上执行 SNode peephole。
5. 子节点优先写入、确定性去重并生成 EngineData node pool。
6. 组装 archetype callback index/order 和模式静态资源。

`Execute` 的最后一个参数决定返回值，不能通用地删除尾部常量零；这同时保护乘零表达式的结果与 `JumpLoop` 的分支选择。Tutorial 对多个 callback 分组装配时可能再次简化节点树，因此上述返回值契约也必须在重复简化后成立。

源码显式声明 ROM、提供 fallback，或优化后的 callback IR 实际读取 ROM 时，backend 才生成 ROM。其最终布局固定为 NaN、`+Inf`、`-Inf` 三个 float32 前缀，之后连接用户 ROM，再连接动态索引的常量表。常量表在降级时使用以表内容命名的占位 storage（`ir.ConstantTableStorage`），SCCP 把常量下标的读取折叠为表中的值；`frontend.PlaceConstantTables` 在优化之后（fallback ROM 已确定）只放入仍被读取的表，合并去重、按内容排序并改写为 `EngineRom` 偏移；否则 `Artifacts.ROM` 为 nil，build 不写出 `EngineRom`。

## Artifacts 与输出

`compiler.Artifacts` 包含：

```go
type Artifacts struct {
	Configuration *resource.EngineConfiguration
	ROM           []byte
	Play          *resource.EnginePlayData
	Watch         *resource.EngineWatchData
	Preview       *resource.EnginePreviewData
	Tutorial      *resource.EngineTutorialData
	Diagnostics   map[int]string
}
```

`internal/build` 将存在的模式产物 gzip 后原子写入目录。

`internal/compiler/sim` 和 `internal/simexec` 只作为 compiler 的内部语义验证设施，解释最终 Artifacts 的 EngineData node pool，不构成公开产品能力。reference tests、Py final-tree 差分和内部 simulator 共用同一 executor；它不绕过 optimizer/backend，因此用于比较三个优化等级的 callback 返回值、semantic memory、streams 与副作用顺序。Temporary Memory 的物理编号与内容不属于跨优化等级的可观察语义。

Catalog generator 为完整 core RuntimeFunction inventory 生成唯一 simulation metadata，包括 class、arity/result slots、effect、strategy、特殊 shape 标记与 memory/stream 参数角色；同一 RuntimeFunction 的 facade recipe 不得产生写入语义冲突。内部 executor 在访问参数节点前按该生成策略验证 arity/shape 和参数，保留 IEEE NaN/Inf，并对非法 node、argument/state、memory/stream index、缺失 handler 与 step limit 返回结构化 `simexec.ExecutionError`，不得因畸形 EngineData panic。
