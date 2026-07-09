# client

Пакет `client` реализует клиентскую часть распределённой сборки.

Клиент запускается рядом с исходной директорией проекта и отвечает за весь lifecycle одного build с точки зрения пользователя.

## Workflow

`Client.Build` выполняет последовательность:

1. Отправляет координатору `build.Graph` через `/build`.
2. Получает `BuildStarted` с `buildID` и списком недостающих source files.
3. Загружает недостающие файлы через `filecache.Client.Upload`.
4. Отправляет `/signal` с `UploadDone`.
5. Читает streaming status updates.
6. Передаёт stdout, stderr, успешные и неуспешные результаты jobs в `BuildListener`.
7. Возвращает ошибку, если build завершился неуспешно.

## BuildListener

`BuildListener` отделяет транспортный слой от пользовательской реакции на события:

- `OnJobStdout`;
- `OnJobStderr`;
- `OnJobFinished`;
- `OnJobFailed`.

Так клиент можно использовать как основу для CLI, тестового recorder-а или другого пользовательского интерфейса.
