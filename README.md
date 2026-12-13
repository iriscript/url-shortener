# go-musthave-shortener-tpl

Сервис сокращения URL по треку «Сервис сокращения URL».

## Запуск

```
go run ./cmd/shortener -a localhost:8080 -b http://localhost:8080
```

Хранилище выбирается автоматически: PostgreSQL (если задан DSN) → файл (если задан путь) → in-memory.

### Конфигурация

Флаги и переменные окружения; переменная окружения имеет приоритет над флагом.

| Флаг | Переменная | По умолчанию | Назначение |
|---|---|---|---|
| `-a` | `SERVER_ADDRESS` | `localhost:8080` | адрес HTTP-сервера |
| `-b` | `BASE_URL` | `http://localhost:8080` | базовый адрес коротких ссылок |
| `-f` | `FILE_STORAGE_PATH` | — | путь к файлу хранилища |
| `-d` | `DATABASE_DSN` | — | строка подключения к PostgreSQL |
| `-k` | `SECRET_KEY` | `url-shortener-dev-secret` | ключ подписи cookie авторизации |
| `-pprof` | `PPROF_ADDRESS` | — | адрес сервера pprof; пусто — выключен |
| `-memprofilerate` | `MEM_PROFILE_RATE` | `0` | частота сэмплирования кучи, байт на выборку; `0` — значение runtime |
| `-deleter-*` | `DELETER_*` | см. `internal/config` | параметры асинхронного удаления |
| `-audit-*` | `AUDIT_*` | см. `internal/config` | параметры аудита |

### Эндпоинты

`POST /`, `POST /api/shorten`, `POST /api/shorten/batch`, `GET /{id}`,
`GET /api/user/urls`, `DELETE /api/user/urls`, `GET /ping`.

---

# Инкремент 17: бенчмарки, профилирование и оптимизация памяти

## Бенчмарки

```
go test -run='^$' -bench=. -benchmem -count=3 ./internal/...
```

Покрыты ключевые компоненты: HTTP-обработчики целиком через роутер (со всей цепочкой
middleware), оба хранилища, middleware сжатия и авторизации, выдача и разбор JWT.

| Бенчмарк | Что измеряет |
|---|---|
| `BenchmarkShortenPlain` / `ShortenJSON` / `ShortenJSONGzip` | создание короткой ссылки, в том числе по сжатому телу |
| `BenchmarkShortenBatch/size=10,100` | пакетное создание |
| `BenchmarkRedirect` | основной путь чтения |
| `BenchmarkUserURLs/n=10,100,1000` | выдача списка ссылок пользователя |
| `BenchmarkGenerateID` | генерация короткого идентификатора |
| `BenchmarkMemory*` / `BenchmarkFile*` | хранилища (`Save`, `Get`, `GetByUser`, `SaveBatch`, `MarkDeleted`) |
| `BenchmarkGzipResponse` / `GzipRequest` / `GzipPassthrough` | сжатие ответа и распаковка запроса |
| `BenchmarkAuthReusesCookie` / `AuthIssuesCookie` | авторизация по cookie |
| `BenchmarkNewToken` / `ParseToken` / `NewUserID` | JWT |

## Профилирование

Профиль снимается с реально работающего бинарника под нагрузкой. Эндпоинты pprof подняты
на отдельном порту (`-pprof localhost:8081`) и по умолчанию выключены: так они не попадают
в публичную цепочку middleware (иначе gzip сжимал бы сам профиль, а авторизация выдавала бы
cookie на каждый запрос к нему) и не мешают автотестам.

Нагрузку создаёт `cmd/loadgen` — готовых `hey`/`wrk`/`ab` в окружении нет. Генератор
отправляет **фиксированное количество запросов** с **фиксированным seed**, а не работает
заданное время: иначе после оптимизации сервис успел бы обработать больше запросов, и diff
показывал бы разницу в объёме трафика, а не эффект оптимизации.

Снятие профиля (один и тот же скрипт для обоих замеров):

```powershell
powershell -ExecutionPolicy Bypass -File profiles\capture.ps1 -Output profiles\base.pprof   -Requests 100000 -SeedURLs 5000
powershell -ExecutionPolicy Bypass -File profiles\capture.ps1 -Output profiles\result.pprof -Requests 100000 -SeedURLs 5000
```

Обе нагрузки идентичны: 105 000 запросов, 50 воркеров, seed 42, 8 пользователей,
in-memory хранилище, одинаковое распределение по эндпоинтам.

Три детали, без которых замер получается недостоверным:

- **`?gc=1`** — заставляет runtime выполнить сборку мусора перед снимком, иначе
  `inuse_space` считает ещё не собранный мусор и разница между запусками — шум.
- **Профиль запрашивается дважды, сохраняется второй.** `sync.Pool` освобождает объекты
  в два этапа: в начале каждой сборки victim-кэш отбрасывается, а основной кэш переезжает
  в victim. После одной сборки сложенные в пул writer'ы ещё достижимы и считаются живыми,
  поэтому `inuse_space` после добавления пула вырос бы вместо того, чтобы упасть.
- **`-memprofilerate 4096`.** По умолчанию runtime берёт одну выборку на 512 КиБ. При таком
  шаге строки профиля двигаются квантами по 512 КиБ, и реальная разница в несколько мегабайт
  тонет в ошибке дискретизации: первый замер дал по `inuse_space` всего −4.3 % при том, что
  целевая строка падала на −16 %, а половина строк шумела в плюс. С шагом 4 КиБ выборок в 128
  раз больше, и шум исчезает. Значение одинаково для обоих замеров.

Анализ (`-web`/`-svg` недоступны — в окружении нет graphviz, поэтому использованы
`top`, `list`, `peek`):

```powershell
go tool pprof -top -nodecount=30 profiles\base.pprof
go tool pprof -top -nodecount=30 -sample_index=alloc_space profiles\base.pprof
go tool pprof -list 'MemoryRepository..store' profiles\base.pprof
go tool pprof -peek 'net/url.JoinPath$' -sample_index=alloc_space profiles\base.pprof
```

### Что показал базовый профиль

`inuse_space` — 74.8 % удерживаемой памяти приходилось на индекс in-memory хранилища,
причём построчно видно, что это пять параллельных map:

```
ROUTINE ======================== (*MemoryRepository).store
   65.82MB    65.82MB (flat, cum) 74.80% of Total
   20.04MB    20.04MB    150:	r.m[rec.ID] = rec.OriginalURL
   20.02MB    20.02MB    151:	r.byURL[rec.OriginalURL] = rec.ID
    5.75MB     5.75MB    153:		r.byUser[rec.UserID] = append(r.byUser[rec.UserID], rec.ID)
   20.02MB    20.02MB    154:		r.owner[rec.ID] = rec.UserID
```

`alloc_space` — около половины всех аллокаций давал `compress/flate.NewWriter`, а
`net/url.JoinPath` ещё 23 %, причём 99 % вызовов приходило из `UserURLs`:

```
----------------------------------------------------------+-------------
                                         2821.30MB 99.10% |   (*URLHandler).UserURLs
         0     0%     0%  2846.80MB 23.08%                | net/url.JoinPath
                                         1547.65MB 54.36% |   net/url.(*URL).joinPath
                                          990.14MB 34.78% |   net/url.Parse
                                          309.01MB 10.85% |   net/url.(*URL).String
```

### Что оптимизировано

1. **Пул gzip-writer'ов и reader'ов** (`internal/router/middleware/gzip.go`).
   Каждый сжатый ответ создавал новый `gzip.Writer`: `flate.compressor` содержит
   `hashHead [131072]uint32` (512 КиБ), `hashPrev [32768]uint32` (128 КиБ) и окно 64 КиБ —
   около 700 КиБ на ответ. Теперь writer берётся из `sync.Pool` и сбрасывается на текущий
   ответ; `Close()` вызывается строго до возврата в пул, а `Reset(io.Discard)` — чтобы пул
   не удерживал `ResponseWriter` завершённого запроса.
2. **Отказ от `url.JoinPath`** (`internal/handler/handler.go`). Базовый адрес постоянен,
   поэтому префикс вычисляется один раз в `NewURLHandler`, а короткая ссылка — это одна
   конкатенация. Идентификаторы состоят только из `[A-Za-z0-9]`, экранировать нечего.
3. **Один map вместо пяти** в `MemoryRepository`: `m`, `owner` и `deleted` свёрнуты в
   `byID map[string]urlEntry`. Владелец хранится не строкой, а `int32`-индексом в срез
   `users`: разных пользователей на порядки меньше, чем ссылок, поэтому интернирование
   оставляет запись на 24 байтах вместо 40. Это важно дважды — запись и хранится на каждую
   ссылку, и копируется при каждом поиске в map.
4. **Пул буферов в `writeJSON`** вместо `json.Marshal` в новый буфер на каждый ответ.
5. **Одно преобразование тела запроса** в `Shorten` вместо двух `string(body)` и ответ
   через `WriteString` вместо `[]byte(shortURL)`.
6. **Типизированный `errorResponse`** вместо `gin.H` (13 мест) — без map и упаковки в интерфейс.
7. **Ключи контекста gin боксируются один раз**: `c.Set`/`c.Get` принимают `any`, из-за чего
   `contextKey` упаковывался в интерфейс и аллоцировал на каждом обращении (4 раза за запрос).
8. **Одна запись в лог на запрос** вместо двух и один вызов `rand.Uint64` в `generateID`
   вместо восьми `rand.Intn`.

## Результат

```
go tool pprof -top -diff_base=profiles/base.pprof profiles/result.pprof
```

```
File: shortener.exe
Type: inuse_space
Showing nodes accounting for -17.81MB, 20.24% of 88MB total
Dropped 171 nodes (cum <= 0.44MB)
Showing top 15 nodes out of 37
      flat  flat%   sum%        cum   cum%
  -16.03MB 18.22% 18.22%   -16.03MB 18.22%  github.com/iriscript/url-shortener/internal/repository.(*MemoryRepository).store
   -1.34MB  1.52% 19.74%    -1.34MB  1.52%  encoding/json.(*decodeState).literalStore
   -0.22MB  0.24% 19.98%    -0.22MB  0.24%  github.com/iriscript/url-shortener/internal/handler.generateID
   -0.21MB  0.24% 20.22%    -0.21MB  0.24%  github.com/iriscript/url-shortener/internal/repository.(*MemoryRepository).MarkDeleted
   -0.21MB  0.24% 20.46%    -0.62MB   0.7%  github.com/iriscript/url-shortener/internal/handler.(*URLHandler).Shorten
    0.19MB  0.22% 20.24%     0.19MB  0.22%  encoding/json.(*scanner).pushParseState
         0     0% 20.24%     0.35MB   0.4%  encoding/json.(*Decoder).Decode
         0     0% 20.24%     0.33MB  0.37%  encoding/json.(*decodeState).array
         0     0% 20.24%    -1.33MB  1.51%  encoding/json.(*decodeState).object
         0     0% 20.24%    -1.27MB  1.44%  encoding/json.(*decodeState).unmarshal
         0     0% 20.24%    -1.34MB  1.53%  encoding/json.(*decodeState).value
         0     0% 20.24%    -1.50MB  1.71%  encoding/json.Unmarshal
         0     0% 20.24%     0.11MB  0.13%  encoding/json.checkValid
         0     0% 20.24%     0.19MB  0.22%  encoding/json.stateBeginValue
```

Удерживаемая память: **88 МБ → 70.16 МБ, −17.81 МБ (−20.24 %)**. Целевая строка `store` —
**−16.03 МБ**. Построчно видно, за счёт чего: map `owner` на 20 МБ исчез целиком, а
консолидированная запись подорожала всего на 4 МБ.

```
ROUTINE ======================== (*MemoryRepository).store   (result.pprof)
   49.79MB    49.79MB (flat, cum) 70.97% of Total
    5.76MB     5.76MB    198:		r.byUser[rec.UserID] = append(r.byUser[rec.UserID], rec.ID)
   24.02MB    24.02MB    201:	r.byID[rec.ID] = entry
   20.02MB    20.02MB    202:	r.byURL[rec.OriginalURL] = rec.ID
```

Разница в суммарном объёме аллокаций нагляднее:

```
go tool pprof -top -sample_index=alloc_space -diff_base=profiles/base.pprof profiles/result.pprof
```

```
File: shortener.exe
Type: alloc_space
Showing nodes accounting for -130174.41MB, 80.05% of 162626.40MB total
Dropped 420 nodes (cum <= 813.13MB)
Showing top 20 nodes out of 52
      flat  flat%   sum%        cum   cum%
-28855.47MB 17.74% 17.74% -36721.79MB 22.58%  net/url.(*URL).joinPath
-23610.37MB 14.52% 32.26% -23610.37MB 14.52%  net/url.parse
-23300.79MB 14.33% 46.59% -28331.21MB 17.42%  compress/flate.NewWriter (inline)
-18442.50MB 11.34% 57.93% -18442.50MB 11.34%  bytes.growSlice
-18401.62MB 11.32% 69.25% -48130.38MB 29.60%  encoding/json.Marshal
   -7871MB  4.84% 74.08%    -7871MB  4.84%  internal/bytealg.MakeNoZero
 5251.85MB  3.23% 70.86%  5251.85MB  3.23%  github.com/iriscript/url-shortener/internal/handler.(*URLHandler).shortURL (inline)
-4890.23MB  3.01% 73.86% -4890.23MB  3.01%  compress/flate.(*compressor).initDeflate (inline)
```

**−130 174 МБ (−80.05 %)** суммарных аллокаций: со 162.6 ГБ до 32.5 ГБ на одинаковой
нагрузке. Единственная заметная положительная строка — `shortURL` (+5.3 ГБ): конкатенация,
заменившая около 68 ГБ аллокаций `url.JoinPath`.

По количеству объектов (`-sample_index=alloc_objects`) — **−1 030 826 896 (−84.86 %)**,
из них −859 034 878 приходится на `net/url.(*URL).joinPath`.

### Бенчмарки до и после

Медиана трёх прогонов; сравниваются `B/op` и `allocs/op` (они детерминированы), `ns/op` на
этой машине — ориентировочно.

| Бенчмарк | ns/op до → после | B/op до → после | allocs/op до → после |
|---|---|---|---|
| `ShortenJSONGzip` | 318 774 → 41 857 (7.6×) | 874 734 → 19 140 (**−97.8 %**) | 136 → 101 |
| `GzipResponse` | 117 673 → 39 988 (2.9×) | 822 320 → 8 292 (**−99.0 %**) | 46 → 28 |
| `GzipRequest` | 19 884 → 9 844 (2.0×) | 58 365 → 17 072 (−70.8 %) | 33 → 28 |
| `UserURLs/n=1000` | 859 601 → 244 427 (3.5×) | 787 070 → 228 765 (−70.9 %) | 7 094 → 1 086 (−84.7 %) |
| `UserURLs/n=100` | 84 632 → 32 479 (2.6×) | 83 507 → 30 888 (−63.0 %) | 785 → 184 (−76.6 %) |
| `ShortenBatch/size=100` | 179 415 → 133 680 | 131 234 → 84 528 (−35.6 %) | 1 113 → 511 (−54.1 %) |
| `MemorySaveBatch` | 114 195 → 67 395 (1.7×) | 78 631 → 52 930 (−32.7 %) | 406 → 405 |
| `MemorySave` | 1 072 → 786 | 702 → 468 (−33.3 %) | 4 → 4 |
| `MemoryGetByUser/seeded=10000` | 55 019 → 37 092 (1.5×) | 65 536 → 65 536 | 1 → 1 |
| `MemoryGetByUser/seeded=1000` | 3 560 → 2 316 (1.5×) | 6 144 → 6 144 | 1 → 1 |
| `MemoryMarkDeleted` | 22 443 → 15 129 (1.5×) | 3 349 → 3 198 | 299 → 299 |
| `GenerateID` | 79.1 → 21.8 (3.6×) | 8 → 8 | 1 → 1 |
| `Redirect` | 9 300 → 8 397 | 10 182 → 10 155 | 76 → 76 |

Сквозная пропускная способность на одинаковой нагрузке выросла с **1 381 до 2 546 req/s (+84 %)**.

### Честные оговорки

- **`GenerateID` не стал экономнее по памяти** — и не мог: escape-анализ показывает
  `make([]byte, 8) does not escape`, то есть массив и так на стеке, а единственная
  аллокация — возвращаемая строка. Ускорение в 3.6 раза дал отказ от восьми вызовов ГСЧ.
- **Гонки не проверены детектором**: `-race` требует cgo, а в окружении нет C-компилятора.
  Вместо этого корректность пула проверяется тестами
  `TestGzipMiddleware_Concurrent*` и `_RejectedBodyDoesNotPoisonThePool`, которые
  параллельно прогоняют сжатие и распаковку и сверяют каждый ответ побайтово.
- **Первая редакция свёрнутого индекса была медленнее исходной** по CPU: запись `urlEntry`
  со строковым владельцем занимала 40 байт, и `GetByUser` просел с 3 560 до 7 536 нс.
  Интернирование владельца (пункт 3) уменьшило запись до 24 байт и сделало выборку быстрее
  исходной. Этот промежуточный результат в репозиторий не попал, но он — причина, по которой
  владелец хранится индексом, а не строкой.
- **Найдено, но не тронуто** (под выбранной конфигурацией нагрузки не проявляется):
  горутина на каждый запрос удаления (`deleter.go`), копия среза наблюдателей на каждое
  событие аудита (`audit.go`), небуферизованный `json.Encoder` в файловом хранилище
  (`file.go` — хранит те же пять map, что `MemoryRepository` хранил до свёртки).
