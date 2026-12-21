#!/bin/bash
cd "$(dirname "$0")" || exit 1
export PATH="/Applications/Docker.app/Contents/Resources/bin:/usr/local/bin:$PATH"
echo "Не закрывайте окно, пока не закончится настройка."
if ! docker info >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
  echo "Откройте Docker Desktop, дождитесь запуска и откройте этот файл ещё раз."
  read -r -p "Нажмите Enter для выхода. "
  exit 1
fi
if docker compose build bot && docker compose run --rm --no-deps bot setup && docker compose up -d bot; then
  echo "Контейнер запущен. Для проверки отправьте боту /start в Telegram."
else
  echo "Не удалось запустить бота. См. раздел «Если что-то пошло не так» в README."
  read -r -p "Нажмите Enter для выхода. "
  exit 1
fi
read -r -p "Нажмите Enter для выхода. "
