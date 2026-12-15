#!/bin/sh
# Optional two-choice launcher for Linux; the regular CLI also works directly.
set -u
call_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd) || exit 1
call_binary="$call_dir/croc"
if [ ! -x "$call_binary" ]; then
    printf '%s\n' 'Đặt bản Linux tên croc cạnh tệp này và cấp quyền chạy: chmod +x croc'
    exit 1
fi
printf '\n%s\n\n' 'Croc Call — Gọi video và chat bảo mật'
printf '%s\n' '1. Tạo cuộc gọi mới — gửi mã cho người kia' '2. Đã nhận mã — nhập mã để tham gia'
printf '\n%s' 'Chọn 1 hoặc 2: '
IFS= read -r call_choice || exit 0
case "$call_choice" in
    1) exec "$call_binary" --no-update-check call ;;
    2) exec "$call_binary" --no-update-check call --join ;;
    *) printf '%s\n' 'Đã hủy.' ;;
esac
