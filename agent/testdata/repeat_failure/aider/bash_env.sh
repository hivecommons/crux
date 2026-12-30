# shellcheck shell=bash
# Hive repeat-failure BASH_ENV route (hivecommons/hive#14550).
# Written by Hive at agent launch and removed when the check is off; do not edit.
if [[ ${BASH_VERSINFO[0]-0} -ge 4 && -n ${BASH_EXECUTION_STRING-} && ( -z ${__HIVE_RF_PID-} || ${__HIVE_RF_PID-} == "$$" ) ]]; then
export __HIVE_RF_PID=$$
trap -- '__HIVE_RF_STATUS=$?
(
set +euxEo pipefail
trap - ERR
umask 077
LC_ALL=C
f='"'"'__RF_RECORD_PATH__'"'"'
h='"'"'{"agent":"rf-harness","backend":"aider","time":"'"'"'
m=3920
s=$BASH_EXECUTION_STRING
t=
while :; do
e=${s//\\/\\\\}
e=${e//\"/\\\"}
e=${e//$'"'"'\n'"'"'/\\n}
e=${e//$'"'"'\r'"'"'/\\r}
e=${e//$'"'"'\t'"'"'/\\t}
e=${e//[[:cntrl:]]/ }
(( ${#e} <= m )) && break
s=${s:0:m/2}
t='"'"',"truncated":true'"'"'
done
x=false
(( __HIVE_RF_STATUS )) && x=true
d=$(date +%Y-%m-%dT%H:%M:%S%z)
d=${d:0:22}:${d:22}
l="$h$d\",\"raw_command\":\"$e\",\"exit_code\":$__HIVE_RF_STATUS,\"failed\":$x"'"'"',"route":"aider_bashrc"'"'"'"$t}"
for i in 1 2 3; do
[[ ! -L $f && ( ! -e $f || -f $f ) ]] || exit
exec 9>>"$f" || exit
command -v flock >/dev/null && flock -s 9
if [[ /dev/fd/9 -ef $f || ( ! -e /proc/self/fd/9 && -f $f && ! -L $f ) ]]; then printf '"'"'%s\n'"'"' "$l" >&9; exit; fi
exec 9>&-
done
) 2>/dev/null || :
exit $__HIVE_RF_STATUS' EXIT
fi
