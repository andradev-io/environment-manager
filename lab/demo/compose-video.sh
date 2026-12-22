#!/usr/bin/env bash
# Joins the scenes recorded by record.sh into one video (and its poster) in docs/showcase/media, each scene under a
# bar that names the machine and the step. Prints where every scene starts (also in the scenes' chapters.txt), for
# the chapters in site/src/content.ts.
#   lab/demo/compose-video.sh en|pt main|config-server
set -euo pipefail
cd "$(dirname "$0")/../.."
lang=${1:?language: en or pt} video=${2:?video: main or config-server}
source lab/demo/lang/$lang.sh
FFMPEG=${FFMPEG:-ffmpeg}
out=lab/demo/out/$lang/$video
media=docs/showcase/media
: "${FONT:?set FONT to a .ttf file}"

suffix=
[ $lang = en ] || suffix=.$lang

# clip|machine|caption, in the order of the video
case $video in
  main)
    name=demo
    subtitle=$I_main
    scenes="1-admin.mp4|$M_server|$T_admin
2-up.mp4|$M_host|$T_up
3-invite.mp4|$M_server|$T_invite
4-join.mp4|$M_laptop|$T_join
browser/machines.webm|$M_panel|$T_machines
5-profile.mp4|$M_laptop|$T_profile
6-gopass.mp4|$M_laptop|$T_gopass
browser/push.webm|$M_panel|$T_push
7-synced.mp4|$M_laptop|$T_synced"
    ;;
  config-server)
    name=demo-config-server
    subtitle=$I_config
    scenes="1-context.mp4|$M_laptop|$T_context
browser/config.webm|$M_config|$T_config
2-use.mp4|$M_laptop|$T_use"
    ;;
  *) echo "unknown video: $video" >&2; exit 2 ;;
esac

: >$out/list.txt
: >$out/chapters.txt

# The title screen, which is also the poster.
intro=6
printf '%s' envmgr >$out/name.txt
printf '%s' 'environment manager' >$out/long.txt
printf '%s' "$subtitle" >$out/subtitle.txt
printf '%s' "$I_footer" >$out/footer.txt
"$FFMPEG" -v error -y -f lavfi -i "color=0x11111b:s=1280x720:r=25:d=$intro" -vf \
  "drawtext=fontfile=$FONT:textfile=$out/name.txt:fontsize=128:fontcolor=0xa6e3a1:x=(w-tw)/2:y=170,\
drawtext=fontfile=$FONT:textfile=$out/long.txt:fontsize=44:fontcolor=0xcdd6f4:x=(w-tw)/2:y=345,\
drawtext=fontfile=$FONT:textfile=$out/subtitle.txt:fontsize=30:fontcolor=0xa6adc8:x=(w-tw)/2:y=455,\
drawtext=fontfile=$FONT:textfile=$out/footer.txt:fontsize=22:fontcolor=0x6c7086:x=(w-tw)/2:y=625" \
  -c:v libx264 -preset slow -crf 26 -pix_fmt yuv420p "$out/intro.mp4" </dev/null
echo "file 'intro.mp4'" >>$out/list.txt
printf 'chapter %6.1f  %s\n' 0 "$T_intro" | tee -a $out/chapters.txt
at=$intro i=0
while IFS='|' read -r clip machine caption; do
  i=$((i + 1))
  skip=0
  [ -f "$out/${clip%.webm}.skip" ] && skip=$(cat "$out/${clip%.webm}.skip")
  printf '%s' "$machine" >$out/machine.txt
  printf '%s' "$caption" >$out/caption.txt
  "$FFMPEG" -v error -y -ss "$skip" -i "$out/$clip" -an -vf \
    "fps=25,scale=1280:640:force_original_aspect_ratio=decrease,pad=1280:640:(ow-iw)/2:(oh-ih)/2:color=0x1e1e2e,pad=1280:720:0:80:color=0x11111b,\
drawtext=fontfile=$FONT:textfile=$out/caption.txt:fontsize=26:fontcolor=0xcdd6f4:x=28:y=(80-th)/2,\
drawtext=fontfile=$FONT:textfile=$out/machine.txt:fontsize=20:fontcolor=0x11111b:box=1:boxcolor=0xa6e3a1:boxborderw=10:x=w-tw-38:y=(80-th)/2" \
    -c:v libx264 -preset slow -crf 26 -pix_fmt yuv420p "$out/scene-$i.mp4" </dev/null
  echo "file 'scene-$i.mp4'" >>$out/list.txt
  printf 'chapter %6.1f  %s\n' "$at" "$caption" | tee -a $out/chapters.txt
  at=$(awk -v a="$at" -v d="$("$FFMPEG" -i "$out/scene-$i.mp4" </dev/null 2>&1 |
    awk -F'[:, ]+' '/Duration/ { print $3 * 3600 + $4 * 60 + $5 }')" 'BEGIN { print a + d }')
done <<<"$scenes"

mkdir -p $media
"$FFMPEG" -v error -y -f concat -safe 0 -i $out/list.txt -c copy -movflags +faststart $media/$name$suffix.mp4 </dev/null
"$FFMPEG" -v error -y -ss 1 -i $out/intro.mp4 -frames:v 1 -q:v 4 $media/$name-poster$suffix.jpg </dev/null
echo "$media/$name$suffix.mp4: ${at}s, $(du -h $media/$name$suffix.mp4 | cut -f1)" | tee -a $out/chapters.txt
