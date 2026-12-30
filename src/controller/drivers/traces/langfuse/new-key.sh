#!/bin/sh
# Makes the key of an Org's Langfuse, and puts it in two Secrets. Nobody sees or copies it. Apply the Org first: the project's id has its uid.
#
#   new-key.sh --org acme --namespace langfuse-acme \
#     --url https://traces.acme.example.net --check-url http://langfuse-web.langfuse-acme.svc:3000
#
# - langfuse-init, in Langfuse's namespace: Langfuse makes the project and the key from it when it starts. Give it to Langfuse with envFrom.
# - traces-<org>, in loopstrata-system: what the Org's `traces.credential` names.
#
# --init-secret and --secret give them other names. To replace a key, give both a new name: this script never changes a Secret.
#
# The key can read all traces of the Org. So the url must accept new traces and nothing else. The controller checks that, again and again.
# It needs kubectl, openssl, and your right to create Secrets in both namespaces and to read them in Langfuse's.
set -eu
set +x # a trace of this script would show the key

stop() { echo "new-key.sh: $*" >&2; exit 1; }

org='' namespace='' url='' check='' init=langfuse-init secret=''
while [ $# -gt 0 ]; do
  [ $# -gt 1 ] || stop "$1 needs a value"
  case $1 in
    --org) org=$2 ;;
    --namespace) namespace=$2 ;;
    --url) url=$2 ;;
    --check-url) check=$2 ;;
    --init-secret) init=$2 ;;
    --secret) secret=$2 ;;
    *) stop "there's no option $1" ;;
  esac
  shift 2
done
[ -n "$org" ] && [ -n "$namespace" ] && [ -n "$url" ] && [ -n "$check" ] || stop "give --org, --namespace, --url and --check-url"
secret=${secret:-traces-$org}
for name in "$org" "$namespace" "$init" "$secret"; do
  case $name in *[!a-z0-9.-]* | -* | '') stop "'$name' can't be a name in Kubernetes" ;; esac
done

# host gives the host name of an address, in small letters and without the last dot.
host() {
  case $1 in http://?* | https://?*) ;; *) stop "'$1' isn't an address with http or https" ;; esac
  h=${1#*://}; h=${h%%/*}
  case $h in *@*) stop "'$1' has a user in it: give the address only" ;; esac
  h=${h%:*}
  case $h in *[!A-Za-z0-9.-]* | '') stop "'$1' has no host name that a Secret can name" ;; esac
  printf %s "${h%.}" | tr '[:upper:]' '[:lower:]'
}
outside=$(host "$url")
inside=$(host "$check")
[ "$outside" != "$inside" ] || stop "--url and --check-url have the same host. Agents' traces go to that host with the key, so Langfuse's own address needs another one"

uid=$(kubectl get orgs.loopstrata.org "$org" -o 'jsonpath={.metadata.uid}') || stop "there's no Org $org to read. Apply it first"
[ -n "$uid" ] || stop "the Org $org has no uid"
project=$org-$uid

encoded() { printf %s "$1" | openssl base64 -A; }
random() { openssl rand -hex 32; }
value() { kubectl -n "$namespace" get secret "$init" -o "jsonpath={.data.$1}"; }

# A run that stopped halfway goes on with the key that Langfuse may already have.
there=$(kubectl -n "$namespace" get secret "$init" --ignore-not-found -o name) || stop "can't look for the Secret $init in $namespace"
if [ -n "$there" ]; then
  [ "$(value LANGFUSE_INIT_PROJECT_ID)" = "$(encoded "$project")" ] || stop "the Secret $init in $namespace is for another project than $project. Choose another name for it (--init-secret)"
  public=$(value LANGFUSE_INIT_PROJECT_PUBLIC_KEY) private=$(value LANGFUSE_INIT_PROJECT_SECRET_KEY)
  [ -n "$public" ] && [ -n "$private" ] || stop "the Secret $init in $namespace has no key"
else
  public=$(random) private=$(random)
  [ ${#public} = 64 ] && [ ${#private} = 64 ] || stop "openssl makes no random key"
  public=$(encoded "pk-lf-$public") private=$(encoded "sk-lf-$private")
fi

# The key goes through a pipe. In an argument, others on this computer could see it. printf is a part of the shell, so it isn't one.
for_controller() {
  printf '{"apiVersion":"v1","kind":"Secret","metadata":{"name":"%s","namespace":"loopstrata-system","annotations":{"loopstrata.org/hosts":"%s"}},"data":{"public-key":"%s","secret-key":"%s"}}' \
    "$secret" "$outside,$inside" "$public" "$private"
}
for_langfuse() {
  id=$(encoded "$project")
  printf '{"apiVersion":"v1","kind":"Secret","metadata":{"name":"%s","namespace":"%s"},"data":{"LANGFUSE_INIT_ORG_ID":"%s","LANGFUSE_INIT_PROJECT_ID":"%s","LANGFUSE_INIT_PROJECT_PUBLIC_KEY":"%s","LANGFUSE_INIT_PROJECT_SECRET_KEY":"%s"}}' \
    "$init" "$namespace" "$id" "$id" "$public" "$private"
}

# First only a try, so that nothing is made if the second Secret can't be.
for_controller | kubectl create --dry-run=server -f - >/dev/null || stop "can't create the Secret $secret in loopstrata-system, so nothing was made. If it's there already, choose another name for it (--secret)"
[ -n "$there" ] || for_langfuse | kubectl create -f - >/dev/null || stop "can't create the Secret $init in $namespace, so nothing was made"
for_controller | kubectl create -f - >/dev/null || stop "can't create the Secret $secret in loopstrata-system. $init is in $namespace: run this again, and it goes on with that key"

cat <<EOF
The key is in two Secrets: $init in $namespace, and $secret in loopstrata-system.

1. Give Langfuse all of $init as its environment (envFrom), and start it again.
2. Say this in the Org $org:

  traces:
    driver: langfuse
    url: $url
    credential: { name: $secret }
    config: { checkUrl: "$check" }

The Org's TracesReady is True about a minute after both are done.
EOF
