#!/bin/bash
# Harbor installer for macOS. It downloads Harbor from your Harbor server, checks
# the download, and installs it with your permission (it asks for your password).
#
# Everything that is downloaded, unpacked and run lives in a folder that only
# the administrator account (root) can open, so nothing on this Mac can swap the
# files between the checks and the install.
SERVER='@@SERVER@@'
CODE='@@CODE@@'
PUBLIC_KEY='@@PUBKEY@@'
PATH=/usr/bin:/bin:/usr/sbin:/sbin
export PATH

work=''

say() { printf '%s\n' "$*"; }

step() { printf '\nStep %s of 6: %s\n' "$1" "$2"; }

cleanup() {
    cd / || true
    if [ -n "$work" ]; then
        sudo -n /bin/rm -rf "$work" 2>/dev/null
    fi
}

finish() {
    printf '\n'
    read -r -n 1 -s -p 'Press any key to close this window.' _ </dev/tty 2>/dev/null
    printf '\n'
}

fail() {
    printf '\nHarbor could not be installed.\n%s\n' "$*" >&2
    finish
    exit 1
}

trap cleanup EXIT
trap 'exit 1' INT TERM

@@VERIFY@@

say 'Harbor installer'
say 'This sets up Harbor on this Mac and links it to your Harbor app.'

step 1 'Checking this Mac'
[ "$(uname -s)" = Darwin ] || fail 'This installer is for a Mac. Open the link from the Harbor app on the computer you want to add.'
machine=$(uname -m)
if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then
    machine=arm64
fi
case "$machine" in
    arm64) arch=arm64 ;;
    x86_64) arch=amd64 ;;
    *) fail "This Mac type ($machine) is not supported by Harbor." ;;
esac
say "This is a Mac with $arch."
archive_url=''
archive_sha=''
archive_sig=''
@@ARCHIVES@@
[ -n "$archive_url" ] || fail "The Harbor server does not have the installer for this Mac ($arch). Ask whoever runs your Harbor server to add it."

step 2 'Getting permission'
say 'Your Mac will now ask for your password. Type it and press Return.'
say 'Nothing shows on screen while you type. That is normal.'
sudo -v || fail 'Harbor needs an administrator password to install. Nothing was installed.'
work=$(sudo /usr/bin/mktemp -d /private/tmp/harbor.XXXXXXXXXX) || fail 'Could not create a protected temporary folder.'
sudo /bin/chmod 700 "$work" || fail 'Could not protect the temporary folder.'
archive="$work/harbor.tar.gz"

step 3 'Downloading Harbor'
sudo /usr/bin/curl -q --fail --location --tlsv1.2 --connect-timeout 20 --progress-bar --output "$archive" "$archive_url" \
    || fail "The download from $SERVER did not work. Check that this Mac is online and run this file again."
say 'Download finished.'

step 4 'Checking the download is complete, unchanged and from the Harbor publisher'
actual=$(sudo /bin/cat "$archive" | shasum -a 256 | cut -d ' ' -f 1)
[ "$actual" = "$archive_sha" ] || fail 'The downloaded file does not match what the Harbor server published, so it was not used. Run this file again. If it keeps happening, tell whoever runs your Harbor server.'
say 'The file is intact.'
if [ -n "$PUBLIC_KEY" ]; then
    [ -n "$archive_sig" ] || fail 'The Harbor server did not publish a signature for this download, so it was not used.'
    signature=$(/usr/bin/curl -q --fail --silent --location --tlsv1.2 --connect-timeout 20 "$archive_sig") \
        || fail "The signature download from $SERVER did not work. Run this file again."
    sudo /bin/cat "$archive" | harbor_verify_signature "$PUBLIC_KEY" "$signature" \
        || fail 'The download is not signed by the Harbor publisher key, so it was not used. Tell whoever runs your Harbor server.'
    say "The signature is valid. Harbor signing key: $PUBLIC_KEY"
    say 'It should match the signing key shown in your Harbor app.'
else
    say 'This server publishes no signing key, so only the file hash was checked.'
fi

step 5 'Unpacking'
sudo /bin/mkdir "$work/files" && sudo /usr/bin/tar -xzf "$archive" --no-same-owner -C "$work/files" || fail 'The download could not be unpacked.'
sudo /bin/test -f "$work/files/harbor-setup" || fail 'The download did not contain the Harbor setup program.'
sudo /bin/chmod +x "$work/files/harbor-setup" "$work/files/harbor-agent" || fail 'Could not prepare the unpacked files.'
say 'Unpacked.'

step 6 'Installing Harbor and linking this Mac'
if ! sudo "$work/files/harbor-setup" install --server "$SERVER" --code "$CODE"; then
    fail 'The Harbor setup program stopped with a problem. The lines above say what went wrong. A pairing code works once and lasts 15 minutes, so you may need a new one from Add a computer in the Harbor app.'
fi

printf '\nAll done. Harbor is installed and running on this Mac.\n'
say 'It will show up in the Harbor app within a minute.'
printf '\nOne last step is needed on this Mac:\n'
say '  Open System Settings, then Privacy & Security, then Screen Recording,'
say '  and turn on harbor-agent. Without it Harbor cannot see which window is open.'
printf '\nTo keep Harbor from being switched off:\n'
say '  Starting the Mac in Safe Mode turns off programs like Harbor. Turn on FileVault'
say '  (System Settings, Privacy & Security) and, on a Mac with an Intel chip, set a'
say '  firmware password. Without them anyone at the keyboard can start in Safe Mode.'
finish
