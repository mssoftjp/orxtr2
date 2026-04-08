# 精度優先で進める prompt token 削減

## 背景と方針

現状の `orxtr2` は、phase prompt に前段 artifact や structured result をかなり直接埋め込んでいる。

具体的には以下が token を押し上げている。

- `plan.md` の全文注入
- `review` に対する `inspect.md` / `inspect2.md` 本文注入
- `router` に対する `handoff` 本文と `latest result` 全文注入
- `inspect` / `review` 向け diff の厚い注入

一方で、精度を維持するには「何でも path 参照化」するのは危険である。Claude のレビューでも、以下の点が高リスクとして指摘された。

- `inspect` を `diff --stat` のみに落とすのは correctness regression
- `review` から `inspect` の prose を完全に削ると reasoning context が落ちる
- `implement` から full `plan.md` を外すと実装詳細が失われる
- `router` は縮めてよいが、`handoff` まで大きく削るのは ROI が低い

したがって本変更の方針は、

1. **精度に効く prompt は残す**
2. **冗長な全文注入だけを削る**
3. **prose を完全に消すのではなく、structured summary + 短い prose summary に寄せる**
4. **A/B で token と品質の両方を測る**

とする。

---

## 変更 1: plan artifact 注入を phase 別に分ける

**対象**: `internal/phase/runtime.go` — `buildPhasePrompt()`

### 現状

`plan` 以外の全 phase に `plan.md` 全文をそのまま注入している。

これは安全だが、同じ長文が複数 phase に繰り返し入るため token 消費が大きい。

### 変更方針

`plan.md` の扱いを phase ごとに分ける。

- `implement`
  - **full `plan.md` を維持**
  - implement は設計理由・順序・詳細タスクを最も必要とするため、ここは削らない
- `check` / `inspect` / `review` / `fix`
  - **compact plan summary** のみ注入
  - あわせて `Plan path: .../plan.md` を渡す
- `acceptance`
  - 既存のままでもよいが、token 削減効果が小さいなら compact summary に揃える

### compact plan summary の中身

`plan.md` から以下だけを抽出して prompt に入れる。

- `Checklist`
  - `P-1`, `P-2`, ... の本文をそのまま残す
- `Verification`
  - 各 checklist item の検証観点だけを残す
- `Target files`
  - rationale 全文ではなく、ファイル名と短い理由だけ

以下は compact summary から落とす。

- 長い背景説明
- 詳細な reasoning prose
- 実装順序の長文説明
- 補足の narrative

### 実装イメージ

`runtime.go` に helper を追加する。

```go
func buildPlanPromptContext(planBody string, full bool) string
func summarizePlanArtifact(planBody string) string
```

`summarizePlanArtifact` は Markdown section を見て、`Checklist`, `Target files`, `Verification` を抽出して再構成する。
section が欠けている場合は、全文 truncate ではなく、先頭数 KB を fallback にする。

### 意図

- 実装精度に重要な `implement` だけは full plan を維持
- 後続 phase は checklist と verification 軸だけ見ればよい
- token 削減と精度維持のバランスを取る

---

## 変更 2: review への inspect context を「全文 prose」から「短い summary + structured result」に変える

**対象**: `internal/phase/runtime.go` — `buildPhasePrompt()`

### 現状

`review` phase は、直前 `inspect` / `inspect2` の

- artifact 本文 (`inspect.md` / `inspect2.md`)
- structured result (`summary`, `verdict`, `verified_criteria`, `issues`, `addressed_issues`)

の両方を受け取る。

このうち artifact 本文の全文注入が高コストになりやすい。

### 変更方針

artifact 本文の全文注入はやめる。ただし **完全削除はしない**。

`review` に渡す inspect context は以下にする。

- `Inspect phase: inspect` または `inspect2`
- `Inspect artifact path: .../inspect.md`
- `Inspect summary`
- `Inspect verdict`
- `Inspect verified_criteria`
- `Inspect issues`
- `Inspect addressed_issues`
- `Inspect note`
  - artifact 本文の先頭 1-2KB 程度、または先頭数行だけを prose summary として残す

### 実装イメージ

全文 artifact 注入の代わりに helper を追加する。

```go
func summarizeInspectArtifact(body string) string
```

ルール:

- 先頭の見出しや summary 段落だけを残す
- 2KB を上限に truncate
- 空なら省略

### 意図

- inspect の reasoning context を少し残す
- しかし全文 prose 注入は避ける
- `review` は structured result を一次情報、短い prose を補助情報として使う

---

## 変更 3: inspect / review の diff は役割に応じて維持・縮小する

**対象**: `internal/phase/runtime.go` — `gitWorkingTreeContext()` と `buildPhasePrompt()`

### 現状

`inspect` は `git diff --stat` + bounded diff を受け取る。  
`check` / `review` も working tree context を受け取る。

### 変更方針

Claude の指摘どおり、`inspect` を `diff --stat` のみに落とさない。

新しい方針:

- `implement`
  - diff 不要
- `check`
  - `diff --stat` 中心
  - 必要なら小さい bounded diff
- `inspect`
  - **bounded diff を維持**
  - ただし budget を現状より小さくする余地を持つ
- `review`
  - bounded diff を維持
  - `inspect` より小さい budget でもよい

### budget 調整案

現状の単一 budget を phase 別に分ける。

```go
const (
    inspectDiffBudgetBytes = 24 * 1024
    reviewDiffBudgetBytes  = 12 * 1024
    checkDiffBudgetBytes   = 4 * 1024
)
```

### 意図

- `inspect` の精度を落とさない
- review/check では必要十分な diff に絞る
- prompt token だけでなく、不要な tool-call 誘発も避ける

---

## 変更 4: router prompt は重複を削るが、routing signal は残す

**対象**: `internal/router/router.go` — `buildPrompt()`  
**入力元**: `internal/phase/runtime.go` — `decideNext()`

### 現状

router は以下を prompt に受け取る。

- `Detail JSON`
- `Status JSON`
- `Handoff` 本文
- `Latest result JSON`
- artifact path 一覧
- git summary
- catalog

このうち `Handoff` と `Latest result JSON` はかなり重複している。

### 変更方針

router では **`Latest result JSON` を削減対象の第一候補**にする。

新しい router prompt:

- 維持
  - `Last phase`
  - `Last task_state`
  - `Acceptance failed`
  - `Run budget`
  - `Detail JSON`
  - `Status JSON`
  - `Handoff`
  - `Artifacts`
  - `Git summary`
  - `Catalog`
- 縮小
  - `Latest result JSON`
    - 全文をやめて、短い summary に置換

### 実装イメージ

`runtime.go` 側で短い result summary を組み立てる。

```go
func summarizeResultForRouter(resultPath string) string
```

summary に含めるもの:

- `task_state`
- `verdict`
- `summary_md` の短縮版
- issue 件数
- verified_criteria 件数

### 意図

- router に必要な routing signal は handoff でほぼ足りる
- 重複注入だけを削る
- router 精度を落としにくい

---

## 変更 5: artifact truncation を phase 用途別に整理する

**対象**: `internal/phase/runtime.go`

### 現状

artifact truncation は一律 `8KB` ベースで扱っている。

### 変更方針

一律の artifact truncate に依存するのではなく、用途ごとに上限を持たせる。

- `plan full` for implement
  - 既存上限維持、または 8KB を維持
- `plan summary`
  - summary 自体を 2-4KB に抑える
- `inspect note`
  - 1-2KB
- `router result summary`
  - 1KB 程度

### 意図

- 「長文を切る」のではなく「最初から短い prompt fragment を作る」
- truncate による偶発的な情報欠落を減らす

---

## 変更 6: token 削減の評価を runtime レベルで比較可能にする

**対象**: task/eval の追加、必要なら runtime logging の軽微な補強

### 方針

設計判断がつきにくい箇所は A/B で比較する。

比較対象:

- Baseline
  - 現状実装
- Variant A
  - compact plan summary（implement は full plan 維持）
- Variant B
  - inspect prose 全文削減（summary + structured result）
- Variant C
  - A + B
- Variant D
  - A + B + router `Latest result` 要約化

### 評価指標

最低限、以下を比較する。

- prompt tokens
- completion tokens
- total tokens
- cached tokens
- per-phase tool-call count
- acceptance success rate
- review issue count
- fix count
- retryable_error count

### 評価シナリオ

最低 3 種類のタスクで測る。

- 小さな bug fix
- 中程度の feature change
- やや大きい refactor

### 判定基準

- total tokens が有意に減る
- acceptance success rate が悪化しない
- review issue count と fix count が大きく悪化しない
- tool-call count が過剰に増えない

---

## 実装順序

### Step 1: plan 注入の phase 別分岐

- `runtime.go`
  - `plan` prompt helper を追加
  - `implement` だけ full plan
  - 他 phase は compact summary
- `runtime_test.go`
  - implement は full plan が入る
  - review/check/fix は compact summary が入る

### Step 2: review 向け inspect context の要約化

- `runtime.go`
  - `inspect` artifact 全文注入を prose summary に置換
- `runtime_test.go`
  - full inspect prose が入らない
  - summary + structured result + artifact path が入る

### Step 3: diff context の phase 別 budget 化

- `runtime.go`
  - diff budget を phase 別定数へ
  - `inspect` / `review` / `check` の budget を分ける
- `runtime_test.go`
  - phase ごとの diff context を確認

### Step 4: router prompt の重複削減

- `runtime.go`
  - `Latest result` summary を生成
- `router.go`
  - `buildPrompt()` の `Latest result JSON` を要約へ置換
- `router_test.go`
  - handoff は残る
  - latest result 全文が入らない

### Step 5: README と task 文書更新

- README に以下を反映
  - prompt 全文注入ではなく、phase 別 summary を使うこと
  - inspect/review の文脈注入方針
  - token 最適化方針

---

## テスト

### unit / integration

- `internal/phase/runtime_test.go`
  - implement は full plan
  - review/check/fix は compact plan
  - review は inspect summary を受ける
  - inspect note が truncate される
  - router 用 latest result summary が短い
- `internal/router/router_test.go`
  - router prompt に handoff はある
  - latest result 全文はない
- `internal/phase/runtime_test.go`
  - diff budget の phase 別挙動

### regression

- `go test ./...`
- `go build ./cmd/orxtr2`

### optional eval

- `task` に A/B 比較手順を別途メモ化してもよい
- live provider test は opt-in のままでよい

---

## 変更しないもの

- `inspect` phase 自体の catalog 構造
- `fix` の issue source が review のみに限定される方針
- `latestReviewContext()` の基本仕様
- acceptance phase の command 実行方式

---

## 期待効果

- implement 精度を落とさず、後続 phase の重複 token を減らせる
- review は inspect の structured result を主として受け取りつつ、短い reasoning prose も残せる
- router は必要な routing signal を維持したまま重複を減らせる
- diff 削減で精度を壊すのではなく、phase ごとに適切な budget に再配分できる

最終的には、**prompt 全文注入をやめるのではなく、phase ごとに必要な粒度へ縮約する**のがこの変更の本質である。
