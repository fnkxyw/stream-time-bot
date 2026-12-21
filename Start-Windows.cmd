@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0" || exit /b 1
echo Не закрывайте окно, пока не закончится настройка.
docker info >nul 2>&1 || goto nodocker
docker compose version >nul 2>&1 || goto nodocker
docker compose build bot || goto failed
docker compose run --rm --no-deps bot setup || goto failed
docker compose up -d bot || goto failed
echo Контейнер запущен. Для проверки отправьте боту /start в Telegram.
pause
exit /b 0
:nodocker
echo Откройте Docker Desktop, дождитесь запуска и откройте этот файл ещё раз.
pause
exit /b 1
:failed
echo Не удалось запустить бота. См. раздел «Если что-то пошло не так» в README.
pause
exit /b 1
