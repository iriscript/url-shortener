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
in-memory хранилище, одинаковое распределение по эндпоинтам. Сессии пользователей
закреплены до старта воркеров, поэтому объём данных совпадает не только по числу
запросов: суммарно по пользователям получилось 336 012 ссылок в первом замере и
336 016 во втором — расхождение в четыре ссылки из 336 тысяч. Это важно, потому что
`UserURLs` даёт 60 % всех аллокаций, и его стоимость линейна по числу ссылок
пользователя.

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

`inuse_space` — 74.2 % удерживаемой памяти приходилось на индекс in-memory хранилища,
причём построчно видно, что это пять параллельных map:

```
ROUTINE ======================== (*MemoryRepository).store
   65.80MB    65.80MB (flat, cum) 74.24% of Total
   20.02MB    20.02MB    200:	r.m[rec.ID] = rec.OriginalURL
   20.01MB    20.01MB    201:	r.byURL[rec.OriginalURL] = rec.ID
    5.75MB     5.75MB    203:		r.byUser[rec.UserID] = append(r.byUser[rec.UserID], rec.ID)
   20.02MB    20.02MB    204:		r.owner[rec.ID] = rec.UserID
```

`alloc_space` — около половины всех аллокаций давал `compress/flate.NewWriter`, а
`net/url.JoinPath` ещё 45.6 %, причём 99.8 % вызовов приходило из `UserURLs`:

```
----------------------------------------------------------+-------------
                                     70042710.64kB 99.80% |   (*URLHandler).UserURLs
                                       120927.49kB  0.17% |   (*URLHandler).shortenBatch
                                        18769.88kB 0.027% |   (*URLHandler).shortenURL
         0     0%     0% 70182408kB 45.61%                | (*URLHandler).shortURL
                                        70182408kB   100% |   net/url.JoinPath
----------------------------------------------------------+-------------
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
Showing nodes accounting for -19036.65kB, 20.98% of 90757.75kB total
Dropped 167 nodes (cum <= 453.79kB)
Showing top 15 nodes out of 33
      flat  flat%   sum%        cum   cum%
-16400.57kB 18.07% 18.07% -16400.57kB 18.07%  github.com/iriscript/url-shortener/internal/repository.(*MemoryRepository).store
-2374.52kB  2.62% 20.69% -2374.52kB  2.62%  encoding/json.(*decodeState).literalStore
 -213.27kB  0.23% 20.92%  -213.27kB  0.23%  github.com/iriscript/url-shortener/internal/repository.(*MemoryRepository).MarkDeleted
  -44.26kB 0.049% 20.97%   148.70kB  0.16%  github.com/iriscript/url-shortener/internal/handler.(*URLHandler).Shorten
   -4.02kB 0.0044% 20.98% -16729.35kB 18.43%  github.com/iriscript/url-shortener/internal/handler.(*URLHandler).ShortenBatch
         0     0% 20.98%  -655.61kB  0.72%  encoding/json.(*Decoder).Decode
         0     0% 20.98%  -635.74kB   0.7%  encoding/json.(*decodeState).array
         0     0% 20.98% -2362.40kB  2.60%  encoding/json.(*decodeState).object
         0     0% 20.98% -2434.54kB  2.68%  encoding/json.(*decodeState).unmarshal
         0     0% 20.98% -2370.41kB  2.61%  encoding/json.(*decodeState).value
         0     0% 20.98% -1738.85kB  1.92%  encoding/json.Unmarshal
         0     0% 20.98% -18782.97kB 20.70%  github.com/gin-gonic/gin.(*Context).Next
```

Удерживаемая память: **88.63 МБ → 70.06 МБ, −18.59 МБ (−20.98 %)**. Целевая строка `store` —
**−16.02 МБ**. Построчно видно, за счёт чего: map `owner` на 20 МБ исчез целиком, а
консолидированная запись подорожала всего на 4 МБ.

```
ROUTINE ======================== (*MemoryRepository).store   (result.pprof)
   49.78MB    49.78MB (flat, cum) 71.05% of Total
    5.75MB     5.75MB    235:		r.byUser[rec.UserID] = append(r.byUser[rec.UserID], rec.ID)
   24.02MB    24.02MB    238:	r.byID[rec.ID] = entry
   20.01MB    20.01MB    239:	r.byURL[rec.OriginalURL] = rec.ID
```

Разница в суммарном объёме аллокаций нагляднее:

```
go tool pprof -top -sample_index=alloc_space -diff_base=profiles/base.pprof profiles/result.pprof
```
```
File: shortener.exe
Type: alloc_space
Showing nodes accounting for -116029.52MB, 77.22% of 150264.79MB total
Dropped 402 nodes (cum <= 751.32MB)
Showing top 20 nodes out of 51
      flat  flat%   sum%        cum   cum%
-28999.99MB 19.30% 19.30% -36905.15MB 24.56%  net/url.(*URL).joinPath
-23722.77MB 15.79% 35.09% -23722.77MB 15.79%  net/url.parse
-23286.23MB 15.50% 50.58% -28311.94MB 18.84%  compress/flate.NewWriter (inline)
-22401.97MB 14.91% 65.49% -22401.97MB 14.91%  bytes.growSlice
-7909.46MB  5.26% 70.76% -7909.46MB  5.26%  internal/bytealg.MakeNoZero
 5276.19MB  3.51% 67.24% -63261.32MB 42.10%  github.com/iriscript/url-shortener/internal/handler.(*URLHandler).shortURL
-4887.23MB  3.25% 70.50% -4887.23MB  3.25%  compress/flate.(*compressor).initDeflate (inline)
-2636.31MB  1.75% 72.25% -2636.31MB  1.75%  path.(*lazybuf).append (inline)
-2634.46MB  1.75% 74.00% -7905.16MB  5.26%  path.Join
-1743.55MB  1.16% 76.92% -1743.55MB  1.16%  compress/flate.(*dictDecoder).init (inline)
```

**−116 030 МБ (−77.22 %)** суммарных аллокаций: со 150.3 ГБ до 34.2 ГБ на одинаковой
нагрузке. Единственная заметная положительная строка — `shortURL` (+5.3 ГБ): конкатенация,
заменившая около 68 ГБ аллокаций `url.JoinPath`.

По количеству объектов (`-sample_index=alloc_objects`) — **−1 036 017 658 (−84.88 %)**,
из них −863 374 363 приходится на `net/url.(*URL).joinPath`.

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

Сквозная пропускная способность на одинаковой нагрузке выросла с **1 578 до 2 553 req/s (+62 %)**:
105 000 запросов за 1 мин 6.5 с против 41.1 с.

### Честные оговорки

- **`GenerateID` не стал экономнее по памяти** — и не мог: escape-анализ показывает
  `make([]byte, 8) does not escape`, то есть массив и так на стеке, а единственная
  аллокация — возвращаемая строка. Ускорение в 3.6 раза дал отказ от восьми вызовов ГСЧ.
- **«До»-профиль реконструирован, а не снят с исторического коммита.** Подходящего
  коммита не существует: в `8f4551d` ещё нет ни `-pprof`, ни `cmd/loadgen`, то есть снять
  профиль там нечем. Поэтому `base.pprof` снят с копии текущего дерева, в которой точечно
  откачены ровно три измеряемые оптимизации: `shortURL` возвращён к `url.JoinPath`, пулы
  gzip убраны, свёрнутый индекс `MemoryRepository` развёрнут обратно в пять map. Копия
  проходит те же тесты `./internal/handler`, `./internal/router/...` и `./internal/repository`,
  то есть отличается от рабочего дерева только стоимостью, не поведением. Побочный след:
  в `Build ID` внутри `base.pprof` виден путь временной папки, из которой собирался бинарник.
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
