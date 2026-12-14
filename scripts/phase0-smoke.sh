#!/bin/sh
# Synthetic fixtures only. Run with an empty, disposable working directory.
set -eu
umask 077
tool=$(dirname "$0")/phase0.py
ffmpeg -nostdin -v error -f lavfi -i testsrc2=s=160x120:r=12 -f lavfi -i sine=frequency=440 \
  -t 92 -c:v libx264 -preset ultrafast -c:a aac plain.mp4
python3 "$tool" verify plain.mp4 --l2
python3 "$tool" baseline plain.mp4
ffmpeg -nostdin -v error -i plain.mp4 -t 5 -an -c:v copy silent.mp4
python3 "$tool" verify silent.mp4
# Non-secret test keys for a locally generated encrypted fixture.
printf 0123456789abcdef0123456789abcdef > good.hex
printf 00000000000000000000000000000000 > wrong.hex
ffmpeg -nostdin -v error -i plain.mp4 -t 5 -c:v libx265 -pix_fmt yuv420p10le \
  -x265-params log-level=error:pools=none -c:a ac3 source.mp4
python3 "$tool" verify source.mp4
ffmpeg -nostdin -v error -i source.mp4 -c:v copy -c:a aac -encryption_scheme cenc-aes-ctr \
  -encryption_key "$(cat good.hex)" -encryption_kid 11223344556677889900aabbccddeeff protected.mp4
python3 "$tool" verify protected.mp4 --encrypted --key good.hex --l2 --keep review
python3 "$tool" verify protected.mp4 --encrypted --key wrong.hex --expect-rejection
ffmpeg -nostdin -v error -i plain.mp4 -t 4 -an -c:v libvvenc -preset faster \
  -pix_fmt yuv420p10le -strict experimental vvc.mp4
python3 "$tool" verify vvc.mp4

# Optional review evidence from the generated test pattern only.
if [ "${SYNTHETIC_PREVIEW:-0}" = 1 ]; then
  for media in review/out.mp4 review/index.m3u8; do
    ffmpeg -nostdin -v error -i "$media" -ss 1 -frames:v 1 -c:v mjpeg -f image2pipe preview.jpg
    ffmpeg -nostdin -v error -i "$media" -t 0.5 -ar 16000 -ac 1 preview.wav
    printf 'PREVIEW %s ' "$media"
    base64 -w 0 preview.jpg
    printf ' '
    base64 -w 0 preview.wav
    printf '\n'
    rm preview.jpg preview.wav
  done
fi
