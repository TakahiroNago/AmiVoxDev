# AmiVoxDev

声で動かす GitHub AI アシスタント。日本語で話しかけると、GitHub の Issue やリポジトリを検索・要約・分析し、Issue の作成やコメント投稿まで行えます。

![声で「Tauri で help wanted の Issue を探して」と入力し、検索結果がカードで並んだ画面](docs/images/search-results.png)

- 音声認識: [AmiVoice API](https://acp.amivoice.com/main/)（同期 HTTP、ログ保存なし）
- 意図理解とツール呼び出し: OpenAI Responses API
- GitHub 操作: GitHub REST API

設計の考え方と、単語登録の効果を測った結果は、Zenn の記事にまとめています: [声で Issue を探して起票する。AmiVoice API と AI エージェントで作る GitHub アシスタント](https://zenn.dev/takahiro_nago/articles/article-amivoxdev-voice-github-assistant)

```
「Tauri で help wanted の Issue を探して」
「2番目の Issue を初心者向けに説明して」
「この Issue の実装方針を考えて」
「この Issue にコメントする文章を作って」
「この Issue を自分のリポジトリ TakahiroNago/amivoxdev-demo に登録して」
```

GitHub への書き込みは、画面の確認ダイアログで「実行する」を押したときにだけ行われます。「実行して」と話しかけても書き込まれません。

## 必要なもの

- Docker と Docker Compose
- マイクが使えるブラウザ（Chrome / Edge / Firefox の最新版）
- 次の 3 つのキー

| キー | 取得先 | 用途 |
|---|---|---|
| `AMIVOICE_API_KEY` | [AmiVoice API マイページ](https://acp.amivoice.com/)の APPKEY | 音声認識 |
| `OPENAI_API_KEY` | [OpenAI Platform](https://platform.openai.com/) | AI エージェント |
| `GITHUB_TOKEN` | GitHub の Personal Access Token（下記） | GitHub 操作 |

キーが未設定でも起動はでき、画面上部の接続状態に「未設定」と表示されます。GitHub トークンがなくても公開情報の検索は動きます（レート制限は厳しくなります）。

## 起動方法

```sh
cp .env.example .env    # Windows の PowerShell では: Copy-Item .env.example .env
# .env を開いて 3 つのキーを記入する

docker compose up --build -d
```

ブラウザで <http://localhost:5273> を開きます。マイクは `localhost` か HTTPS でしか使えないため、IP アドレスではなく `localhost` でアクセスしてください。

停止は `docker compose down` です。ポート 5273 が使用中のときは `.env` に `APP_PORT=別のポート` を書いてください。

## GitHub トークンの発行

トークンの種類によってできることが違います。

| やりたいこと | 必要なトークン |
|---|---|
| 公開リポジトリの検索・閲覧 | なしでも可 |
| 自分のリポジトリに Issue を作る | fine-grained PAT（対象リポジトリの **Issues: Read and write**） |
| 他人の公開リポジトリの Issue にコメントする | classic PAT（スコープ **`public_repo`**） |

fine-grained PAT は、自分がメンバーでない公開リポジトリには書き込めません（[GitHub のドキュメント](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens)に制限として記載されています）。OSS の Issue にコメントしたい場合は classic PAT が必要です。

**fine-grained PAT（推奨。自分のリポジトリだけに書き込む場合）**

1. GitHub の Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token
2. Repository access で「Only select repositories」を選び、Issue を作りたいリポジトリだけを指定する
3. Permissions → Repository permissions → **Issues** を「Read and write」にする
4. 有効期限を設定して発行し、`.env` の `GITHUB_TOKEN` に貼り付ける

**classic PAT（他人のリポジトリにコメントする場合）**

1. Personal access tokens → Tokens (classic) → Generate new token
2. スコープは **`public_repo`** だけにチェックを入れる（`repo` 全体は不要）
3. 有効期限を設定して発行する

どちらの場合も、権限は必要最小限に、有効期限は短めにしてください。

## 設定項目

すべて環境変数（`.env`）で指定します。

| 変数 | 既定値 | 説明 |
|---|---|---|
| `AMIVOICE_API_KEY` | なし | AmiVoice の APPKEY |
| `AMIVOICE_ENGINE` | `-a-general` | 接続エンジン名。`-a2-ja-general`（日本語 E2E）も指定可 |
| `AMIVOICE_ENDPOINT` | ログ保存なしの URL | `…/v1/nolog/recognize`。ログ保存ありにすると料金は下がるが音声がサービス側に保存される |
| `AMIVOICE_PROFILE_WORDS` | 技術用語の一覧（`-a-general` のみ） | 単語登録。`表記 読み` を `\|` で区切る。設定すると一覧全体を置き換える。`off` で無効。書式は `.env.example` を参照 |
| `OPENAI_API_KEY` | なし | OpenAI の API キー |
| `OPENAI_MODEL` | `gpt-6.2-sol` | ツール呼び出しに対応したモデル |
| `GITHUB_TOKEN` | なし | GitHub の Personal Access Token |
| `APP_PORT` | `5273` | Docker Compose で公開するポート |

## 使い方

1. 中央のマイクボタンを押して話し、もう一度押して止める
2. 認識結果が入力欄に入るので、誤認識があれば直して「送信」を押す
3. AI が GitHub を検索し、結果がカードと文章で表示される
4. カードの「詳細を見る」「説明して」「分析して」で続けて操作できる

「認識結果を確認せずに自動で送信する」をオンにすると、手順 2 を省略できます。キーボードで直接入力して送ることもできます。

## 料金と制限

- **AmiVoice**: 各エンジン毎月 60 分まで無料。超過分は発話区間に対して秒単位で課金されます。1 回の音声は約 16MB まで、録音は 60 秒で自動停止します。
- **OpenAI**: トークン量に応じて課金されます。1 回の依頼につきモデル呼び出しは最大 6 回、ツール呼び出しは最大 12 回に制限しています。
- **GitHub**: 検索 API は認証ありで 1 分あたり 30 回までです。制限に達すると、待ち時間を日本語で表示します。
- アプリ側でも、音声認識とチャットを合わせて 1 分あたり 30 回、書き込みを 1 分あたり 10 回に制限しています。

料金は変わることがあるので、各サービスの公式ページで確認してください。

## セキュリティ

- **キーはバックエンドだけが持ちます。** ブラウザは自分のオリジンの `/api` にしかアクセスせず、キーも外部 API の URL もフロントエンドのコードに含まれません。キーは専用の型で保持し、ログやレスポンスに出力されないことをテストで確認しています。
- **音声は保存しません。** 認識の間だけメモリ上で扱い、ログにも出しません。AmiVoice にはログ保存なしのエンドポイントで送ります。
- **書き込みは承認制です。** AI が呼べるのは「提案を作る」ツールだけで、実行するエンドポイントには到達できません。提案には推測できない使い捨ての ID が付き、10 分で失効します。
- **GitHub 上の文章は信頼しません。** Issue 本文やコメントは「信頼できないデータ」として区切って AI に渡し、そこに書かれた指示には従わないよう指示しています。仮に AI が従ってしまっても、できるのは確認ダイアログを出すところまでです。
- **API はローカル専用です。** バックエンドのポートはホストに公開せず、フロントエンドも `127.0.0.1` にだけ公開します。利用者の認証は実装していないため、インターネットに公開しないでください。

## 開発

Docker を使わずに動かす場合（Go 1.27 以降、Node.js 24 以降）:

```sh
# バックエンド（http://localhost:8787）。.env の内容を環境変数として読み込んでから起動する
cd backend
go run ./cmd/server

# フロントエンド（http://localhost:5273）
cd frontend
npm install
npm run dev
```

テスト（外部 API は呼びません。すべてモックです）:

```sh
cd backend  && go vet ./... && go test ./...
cd frontend && npm run typecheck && npm test
```

### 単語登録の効果を確かめる

<http://localhost:5273/voice-test.html> に、認識テスト用のページがあります。表示された 10 文を 3 巡読み上げると、同じ録音を単語登録なし・ありの両方で認識し、結果をタブ区切りでコピーできます。音声は保存しません。1 回の録音で AmiVoice を 2 回呼ぶので、利用時間は 2 倍かかります。

### 構成

```
backend/
  cmd/server/          エントリーポイント
  internal/
    config/            環境変数の読み込み、Secret 型
    amivoice/          AmiVoice 同期 HTTP クライアント
    github/            GitHub REST クライアント（検索・取得・書き込み）
    openai/            OpenAI Responses API のストリーミングクライアント
    agent/             ツール定義、ツール実行ループ、会話セッション
    actions/           承認待ちの書き込み
    httpapi/           REST / SSE エンドポイント、ミドルウェア
frontend/
  src/
    api/               バックエンド呼び出し
    voice/             録音フックと状態機械
    components/        画面部品
docs/
  zenn-notes.md        技術メモとデモシナリオ
```

### API

| メソッド | パス | 説明 |
|---|---|---|
| GET | `/api/health` | ヘルスチェック |
| GET | `/api/status` | 各サービスの設定と接続状態 |
| POST | `/api/transcribe` | 音声（リクエストボディ）を文字起こしする。`?profile_words=off` を付けると、その 1 回だけ単語登録なしで認識する |
| POST | `/api/chat` | エージェントを実行する（SSE） |
| GET | `/api/github/issues/search` | Issue 検索 |
| GET | `/api/github/repos/search` | リポジトリ検索 |
| GET | `/api/github/repos/{owner}/{repo}` | リポジトリ情報 |
| GET | `/api/github/repos/{owner}/{repo}/issues/{number}` | Issue 詳細 |
| POST | `/api/actions` | 書き込みの提案を登録する（書き込みはしない） |
| POST | `/api/actions/{id}/confirm` | 提案を承認して実行する |
| POST | `/api/actions/{id}/cancel` | 提案を取り消す |

## ライセンス

[MIT License](LICENSE)
