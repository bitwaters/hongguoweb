#!/bin/sh
# No third-party content. A six-second loop bounds test fixture generation time.
set -eu
umask 077
ffmpeg -nostdin -v error -f lavfi -i testsrc2=s=540x960:r=24 -f lavfi -i sine=frequency=440 \
  -vf scale=1080:1920 -t 6 -c:v libx265 -preset ultrafast -pix_fmt yuv420p \
  -x265-params log-level=error:pools=none:keyint=48 -b:v 2400k -c:a aac -ar 48000 loop.mp4
ffmpeg -nostdin -v error -stream_loop -1 -i loop.mp4 -t 92 -c copy portrait.mp4
if [ "${HGWEB_MEDIA_TEST:-0}" = 1 ]; then
  exec media.test -test.v -test.run TestFFmpeg
fi
python3 /tools/phase0.py baseline portrait.mp4 "$@"
