# api

Пакет `api` содержит HTTP/JSON протокол между компонентами `distbuild`.

Он не занимается передачей файлов и артефактов напрямую. Для этого используются отдельные пакеты `filecache` и `artifact`.

## Client <-> Coordinator

Клиент общается с координатором через два endpoint-а:

- `POST /build` - стартует новый build.
- `POST /signal?build_id=...` - отправляет сигнал уже запущенному build.

`/build` принимает `BuildRequest` с графом сборки и возвращает streaming JSON response. Первым сообщением приходит `BuildStarted` с `buildID` и списком недостающих source files. Далее координатор стримит `StatusUpdate` с результатами jobs, ошибкой билда или успешным завершением.

`/signal` сейчас используется для сигнала `UploadDone`: клиент сообщает координатору, что все недостающие исходные файлы загружены и можно начинать планирование jobs.

## Worker <-> Coordinator

Воркеры общаются с координатором через:

- `POST /heartbeat`

В `HeartbeatRequest` воркер сообщает:

- свой `WorkerID`;
- список выполняющихся jobs;
- число свободных слотов;
- завершённые jobs;
- артефакты, появившиеся в локальном кеше.

Координатор отвечает `HeartbeatResponse` со списком jobs, которые воркер должен запустить.

## Реализация

В пакете есть клиенты и handlers для обоих направлений:

- `BuildClient` и `BuildHandler`;
- `HeartbeatClient` и `HeartbeatHandler`;
- интерфейсы `Service` и `HeartbeatService`.

Все запросы пробрасывают `context.Context`, а streaming response для `/build` использует `http.ResponseController.Flush`, чтобы клиент получал статусы по мере выполнения сборки.
