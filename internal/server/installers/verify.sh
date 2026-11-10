# harbor_reverse_hex PREFIX: prints a hex string with its bytes in reverse
# order and upper case, the form bc reads for a little-endian number.
harbor_reverse_hex() {
    local s="$1" out='' i
    for ((i = ${#s} - 2; i >= 0; i -= 2)); do
        out="$out${s:i:2}"
    done
    printf '%s' "$out" | tr 'a-f' 'A-F'
}

# harbor_verify_signature PUBLIC_KEY_HEX SIGNATURE_HEX: checks an Ed25519
# signature over the bytes on standard input. Succeeds only when it is valid.
harbor_verify_signature() {
    local pub="$1" sig="$2" digest result
    case "$pub" in *[!0-9a-f]* | '') return 1 ;; esac
    case "$sig" in *[!0-9a-f]* | '') return 1 ;; esac
    [ "${#pub}" -eq 64 ] && [ "${#sig}" -eq 128 ] || return 1
    digest=$({ printf '%s%s' "${sig:0:64}" "$pub" | xxd -r -p; cat; } | shasum -a 512 | cut -d ' ' -f 1)
    [ "${#digest}" -eq 128 ] || return 1
    result=$({
        printf 'ibase=16\nav=%s\nrv=%s\nsv=%s\nkv=%s\nibase=A\n' \
            "$(harbor_reverse_hex "$pub")" "$(harbor_reverse_hex "${sig:0:64}")" \
            "$(harbor_reverse_hex "${sig:64:64}")" "$(harbor_reverse_hex "$digest")"
        cat <<'HARBOR_BC'
@@ED25519_BC@@
HARBOR_BC
    } | bc 2>/dev/null)
    [ "$result" = 1 ]
}
