# Bridge

Bridge is a TCP and UDP proxy tool Support http(s)-connect socks4/4a/5/5h ssh shadowsocks proxycommand

[![Build](https://github.com/wzshiming/bridge/actions/workflows/go-cross-build.yml/badge.svg)](https://github.com/wzshiming/bridge/actions/workflows/go-cross-build.yml)
[![GoDoc](https://godoc.org/github.com/wzshiming/bridge?status.svg)](https://godoc.org/github.com/wzshiming/bridge)
[![GitHub license](https://img.shields.io/github/license/wzshiming/bridge.svg)](https://github.com/wzshiming/bridge/blob/master/LICENSE)

- [English](https://github.com/wzshiming/bridge/blob/master/README.md)
- [简体中文](https://github.com/wzshiming/bridge/blob/master/README_cn.md)

## Supported protocols

Each proxy is a [permuteproxy](https://github.com/wzshiming/permuteproxy) URI.

| Scheme | Dial TCP | Dial UDP | Listen |
| --- | --- | --- | --- |
| `socks5://` `socks5h://` | yes | yes | yes |
| `socks4://` `socks4a://` | yes | no | yes |
| `http://` `https://` | yes | no | no |
| `ssh://` | yes | yes, when the server runs commands | yes |
| `ss://` `shadowsocks://` | yes | yes | no |
| `cmd:` `command:` | yes | no | yes |
| `nc:` `netcat:` | yes | yes | yes |

A proxy takes layers, joined with `+`: `tls`, `snappy`, `lz4`, `zstd` and `quic`, as in `socks5+tls://`, `http+zstd://` or `socks5+quic://`.  
`quic` carries the proxy over QUIC, on UDP, and takes the options of `tls`.

## Example

Mapping example.org:80 TCP port to 8080 port of the local machines.  

``` shell
bridge -b :8080 -p example.org:80
# `curl -H 'Host: example.org' 127.0.0.1:8080` will return to the target page
```

Proxy that can go through various protocols.  

``` shell
bridge -b :8080 -p example.org:80 -p ssh://username:password@my_server:22
bridge -b :8080 -p example.org:80 -p ssh://username@my_server:22?identity_file=~/.ssh/id_rsa
bridge -b :8080 -p example.org:80 -p socks5://username:password@my_server:1080
bridge -b :8080 -p example.org:80 -p http://username:password@my_server:8080
bridge -b :8080 -p example.org:80 -p 'socks5+tls://my_server:1080?tls_ca_file=ca.pem'
bridge -b :8080 -p example.org:80 -p 'cmd:nc %h %p'
bridge -b :8080 -p example.org:80 -p 'cmd:ssh sshserver nc %h %p'
bridge -b :8080 -p example.org:80 -p 'nc:ssh sshserver'
```

It can also go through multi-level proxy.  
The proxy after the target is the one nearest the target, the last one is the one dialed first.  

``` shell
bridge -b :8080 -p example.org:80 -p http://username:password@my_server2:8080 -p http://username:password@my_server1:8080
bridge -b :8080 -p example.org:80 -p socks5://my_server3:1080 -p ssh://username@my_server2 -p http://my_server1:8080
```

Several proxies joined with `|` share one level: each connection takes the least used, and one that fails is used less.  

``` shell
bridge -b :8080 -p example.org:80 -p 'socks5://my_server1:1080|socks5://my_server2:1080'
```

Using proxy protocol(http/socks4/socks5/ssh) instead of direct TCP forwarding.  

``` shell
bridge -b :8080 -p -
bridge -b :8080 -p - -p http://username:password@my_server1:8080
# `http_proxy=http://127.0.0.1:8080 curl example.org` Will be the proxy
```

A bare address is `any://`, which serves http, socks4, socks5 and ssh on one port.  
A scheme serves that protocol alone, with credentials and layers if given.  
Protocols listed at one address with `|` are served by `any://` together, so they must take the same credentials.  

``` shell
bridge -b any://username:password@:8080 -p -
bridge -b socks5://username:password@:1080 -p -
bridge -b 'socks5+tls://:1080?tls_cert_file=cert.pem&tls_key_file=key.pem' -p -
bridge -b 'socks5+quic://:1080?tls_cert_file=cert.pem&tls_key_file=key.pem' -p -
bridge -b 'socks5://:1080|http://:8080' -p -
```

A server over `quic` is carried by datagrams, as are the datagrams a shadowsocks server takes at its port:  
`--allow` drops those of other addresses, `--idle-timeout` and `--debug` do not apply to them.  
Listening through a proxy takes streams only, as no proxy binds a datagram socket at an address of its far side:  
there a shadowsocks server relays TCP alone, and a server over `quic` is refused.  

You can also use ssh to listen for port mapping from local port to server port,  
due to the limitation of sshd, only 127.0.0.1 ports can be monitored.  
if you want to provide external services,  
you need to change the 'GatewayPorts no' in /etc/ssh/sshd_config to yes  
and then reload sshd.  

``` shell
bridge -b :8080 -b ssh://username:password@my_server:22 -p 127.0.0.1:80
```

Listening goes through multi-level proxy too: the last proxy listens, through the ones after it.  
ssh, socks4, socks5, `cmd:` and `nc:` can listen; a socks proxy accepts one connection per listen, as BIND does.  

``` shell
# my_server2 listens at :8080, reached through my_server1
bridge -b :8080 -b ssh://username@my_server2 -b socks5://my_server1:1080 -p 127.0.0.1:80
# the same for a proxy server: listen through one chain, dial through another
bridge -b :8080 -b ssh://username@my_server2 -p - -p http://my_server3:8080
```

The target can be UDP: what the connection writes leaves as datagrams, each read is one that came back.  
Through multi-level proxy the datagrams cross every level, so each level has to carry them:  
socks5 and shadowsocks relay them, ssh and `nc:` run netcat for them, which the ssh server has to allow and have;  
behind http and socks4 only ssh and `nc:` can.  

``` shell
bridge -b :8080 -p udp://my_udp_server:9000 -p socks5://my_server:1080
bridge -b :8080 -p udp://my_udp_server:9000 -p socks5://my_server2:1080 -p ssh://username@my_server1
```

More of the time I'm acting as a ssh proxy.  

``` text
# in ~/.ssh/config
ProxyCommand bridge -p %h:%p -p "ssh://username@my_server?identity_file=~/.ssh/id_rsa"
```

### Options

Options are the query of a proxy URI; one the proxy does not know is an error.

| Proxy | Options |
| --- | --- |
| `ssh://` | `identity_file`, `identity_data`, `hostkey_file`, `hostkey_data`, `udp_command`; serving: `authorized_file`, `authorized_data`, `allow_exec` |
| `tls` and `quic` layers, `https://` | `tls_server_name`, `tls_skip_verify`, `tls_ca_file`; serving: `tls_cert_file`, `tls_key_file`, `tls_self_signed` |

The host key of an ssh server is not checked unless `hostkey_file` or `hostkey_data` is given.

### Environment

`no_proxy` lists the targets dialed directly instead of through the proxies, `only_proxy` the only ones dialed through them.

## Usage

``` text
Usage: bridge [-c path/to/config] [-t] [-d] \
	[-b=[[(tcp://|unix://)]bind_address]:bind_port \
	[-b=(ssh://|socks4://|socks5://|cmd:|nc:)bridge_bind_address:bridge_bind_port [-b=(socks4://|socks4a://|socks5://|socks5h://|https://|http://|ssh://|ss://|cmd:|nc:)bridge_bind_address:bridge_bind_port ...]]] \
	-p=([(tcp://|udp://|unix://)]proxy_address:proxy_port|-) \
	[-p=(socks4://|socks4a://|socks5://|socks5h://|https://|http://|ssh://|ss://|cmd:|nc:)bridge_proxy_address:bridge_proxy_port ...]
      --allow strings           The allow of remote addresses.
  -b, --bind strings            The first is the listening address, and then the proxy through which the listening address passes.
                                If it is not filled in, it is redirected to the pipeline.
                                Listening goes through ssh, socks4, socks5, cmd: and nc: proxies; http and shadowsocks cannot listen.
  -c, --config strings          load from config and ignore --bind and --proxy
  -d, --debug                   Output the communication data.
      --idle-timeout duration   The idle timeout for connections.
      --pprof string            The pprof address.
  -p, --proxy strings           The first is the dial-up address, followed by the proxy through which the dial-up address passes.
  -t, --to-config               args to config
```

## Installation

Go 1.26 or later is required.

``` shell
go install github.com/wzshiming/bridge/cmd/bridge@latest
```

or

[Download releases](https://github.com/wzshiming/bridge/releases)

or

[Image](https://github.com/wzshiming/bridge/pkgs/container/bridge%2Fbridge)

## License

Licensed under the MIT License. See [LICENSE](https://github.com/wzshiming/bridge/blob/master/LICENSE) for the full license text.
