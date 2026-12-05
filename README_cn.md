# Bridge

Bridge 是一个支持 http(s)-connect socks4/4a/5/5h ssh shadowsocks proxycommand 的 tcp 和 udp 代理工具

[![Build](https://github.com/wzshiming/bridge/actions/workflows/go-cross-build.yml/badge.svg)](https://github.com/wzshiming/bridge/actions/workflows/go-cross-build.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/wzshiming/bridge)](https://goreportcard.com/report/github.com/wzshiming/bridge)
[![GoDoc](https://godoc.org/github.com/wzshiming/bridge?status.svg)](https://godoc.org/github.com/wzshiming/bridge)
[![GitHub license](https://img.shields.io/github/license/wzshiming/bridge.svg)](https://github.com/wzshiming/bridge/blob/master/LICENSE)

- [English](https://github.com/wzshiming/bridge/blob/master/README.md)
- [简体中文](https://github.com/wzshiming/bridge/blob/master/README_cn.md)

## 支持的协议

每个代理都是一个 [permuteproxy](https://github.com/wzshiming/permuteproxy) URI.

| 协议 | 拨号 TCP | 拨号 UDP | 监听 |
| --- | --- | --- | --- |
| `socks5://` `socks5h://` | 支持 | 支持 | 支持 |
| `socks4://` `socks4a://` | 支持 | 不支持 | 支持 |
| `http://` `https://` | 支持 | 不支持 | 不支持 |
| `ssh://` | 支持 | 服务端允许执行命令时支持 | 支持 |
| `ss://` `shadowsocks://` | 支持 | 支持 | 不支持 |
| `cmd:` `command:` | 支持 | 不支持 | 支持 |
| `nc:` `netcat:` | 支持 | 支持 | 支持 |

代理可以叠加层, 用 `+` 连接: `tls`, `snappy`, `lz4`, `zstd` 和 `quic`, 例如 `socks5+tls://`, `http+zstd://` 或 `socks5+quic://`.  
`quic` 让代理跑在 QUIC (UDP) 上, 选项与 `tls` 相同.

## 示例

映射 example.org:80 tcp 端口到本机的 8080 端口.  

``` shell
bridge -b :8080 -p example.org:80
# `curl -H 'Host: example.org' 127.0.0.1:8080` 将返回目标的页面
```

可以经过各种协议的代理.  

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

也可以经过多级代理  
紧跟目标的代理离目标最近, 最后一个代理最先被拨号.  

``` shell
bridge -b :8080 -p example.org:80 -p http://username:password@my_server2:8080 -p http://username:password@my_server1:8080
bridge -b :8080 -p example.org:80 -p socks5://my_server3:1080 -p ssh://username@my_server2 -p http://my_server1:8080
```

用 `|` 连接的多个代理处在同一级: 每个连接使用用得最少的那个, 失败的会被少用.  

``` shell
bridge -b :8080 -p example.org:80 -p 'socks5://my_server1:1080|socks5://my_server2:1080'
```

使用代理协议(http/socks4/socks5/ssh)代替直接TCP转发.  

``` shell
bridge -b :8080 -p -
bridge -b :8080 -p - -p http://username:password@my_server1:8080
# `http_proxy=http://127.0.0.1:8080 curl example.org` 将经过代理
```

只写地址等同于 `any://`, 在一个端口上同时提供 http, socks4, socks5 和 ssh.  
写了协议则只提供该协议, 可以带凭据和层.  
用 `|` 列在同一地址上的多个协议由 `any://` 一起提供, 所以它们的凭据必须相同.  

``` shell
bridge -b any://username:password@:8080 -p -
bridge -b socks5://username:password@:1080 -p -
bridge -b 'socks5+tls://:1080?tls_cert_file=cert.pem&tls_key_file=key.pem' -p -
bridge -b 'socks5+quic://:1080?tls_cert_file=cert.pem&tls_key_file=key.pem' -p -
bridge -b 'socks5://:1080|http://:8080' -p -
```

跑在 `quic` 上的服务由数据报承载, shadowsocks 服务在其端口上收的数据报也一样:  
`--allow` 会丢弃其他地址发来的数据报, `--idle-timeout` 和 `--debug` 对它们不起作用.  
经代理监听时只能收流, 因为没有哪种代理能在远端的指定地址上绑定数据报 socket:  
这时 shadowsocks 服务只中继 TCP, 跑在 `quic` 上的服务会被拒绝.  

也可以通过 ssh 监听端口 本地的端口映射到服务器的端口,  
由于 sshd 的限制只能监听 127.0.0.1 的端口,  
如果想提供对外的服务需要把 /etc/ssh/sshd_config 里的 GatewayPorts no 改成 yes 然后重新加载 sshd.  

``` shell
bridge -b :8080 -b ssh://username:password@my_server:22 -p 127.0.0.1:80
```

监听同样可以经过多级代理: 由最后一个代理监听, 经它后面的代理到达.  
ssh, socks4, socks5, `cmd:` 和 `nc:` 可以监听; socks 代理每次监听只接受一个连接, 这是 BIND 的行为.  

``` shell
# my_server2 监听 :8080, 经 my_server1 到达
bridge -b :8080 -b ssh://username@my_server2 -b socks5://my_server1:1080 -p 127.0.0.1:80
# 代理服务也一样: 经一条链监听, 经另一条链拨号
bridge -b :8080 -b ssh://username@my_server2 -p - -p http://my_server3:8080
```

目标可以是 UDP: 连接写入的内容作为数据报发出, 每次读到的是一个返回的数据报.  
经过多级代理时数据报穿过每一级, 所以每一级都要能承载:  
socks5 和 shadowsocks 负责中继, ssh 和 `nc:` 通过执行 netcat 承载, 这需要 ssh 服务端允许执行命令并装有 netcat;  
在 http 和 socks4 之后只有 ssh 和 `nc:` 可用.  

``` shell
bridge -b :8080 -p udp://my_udp_server:9000 -p socks5://my_server:1080
bridge -b :8080 -p udp://my_udp_server:9000 -p socks5://my_server2:1080 -p ssh://username@my_server1
```

更多的时候我是用作 ssh 代理的.  

``` text
# 在 ~/.ssh/config
ProxyCommand bridge -p %h:%p -p "ssh://username@my_server?identity_file=~/.ssh/id_rsa"
```

### 选项

选项写在代理 URI 的查询参数里; 代理不认识的选项会报错.

| 代理 | 选项 |
| --- | --- |
| `ssh://` | `identity_file`, `identity_data`, `hostkey_file`, `hostkey_data`, `udp_command`; 作为服务端: `authorized_file`, `authorized_data`, `allow_exec` |
| `tls` 和 `quic` 层, `https://` | `tls_server_name`, `tls_skip_verify`, `tls_ca_file`; 作为服务端: `tls_cert_file`, `tls_key_file`, `tls_self_signed` |

没有给出 `hostkey_file` 或 `hostkey_data` 时不校验 ssh 服务端的主机密钥.

### 环境变量

`no_proxy` 列出不经代理直接拨号的目标, `only_proxy` 列出仅有的经代理拨号的目标.

## 用法

``` text
Usage: bridge [-c path/to/config] [-t] [-d] \
	[-b=[[(tcp://|unix://)]bind_address]:bind_port \
	[-b=(ssh://|socks4://|socks5://|cmd:|nc:)bridge_bind_address:bridge_bind_port [-b=(socks4://|socks4a://|socks5://|socks5h://|https://|http://|ssh://|ss://|cmd:|nc:)bridge_bind_address:bridge_bind_port ...]]] \
	-p=([(tcp://|udp://|unix://)]proxy_address:proxy_port|-) \
	[-p=(socks4://|socks4a://|socks5://|socks5h://|https://|http://|ssh://|ss://|cmd:|nc:)bridge_proxy_address:bridge_proxy_port ...]
      --allow strings           允许连接的远端地址。
  -b, --bind strings            第一个是侦听地址，然后是侦听地址通过的代理。
                                如果未填写，则重定向到管道。
                                可以经 ssh、socks4、socks5、cmd: 和 nc: 代理监听；http 和 shadowsocks 不能监听。
  -c, --config strings          从配置文件加载，忽略 --bind 和 --proxy。
  -d, --debug                   输出通信数据。
      --idle-timeout duration   连接的空闲超时。
      --pprof string            pprof 地址。
  -p, --proxy strings           第一个是拨号地址，然后是拨号地址通过的代理。
  -t, --to-config               把参数输出为配置。
```

## 安装

需要 Go 1.26 或更高版本.

``` shell
go install github.com/wzshiming/bridge/cmd/bridge@latest
```

or

[Download releases](https://github.com/wzshiming/bridge/releases)

or

[Image](https://github.com/wzshiming/bridge/pkgs/container/bridge%2Fbridge)

## 许可证

软包根据MIT License。有关完整的许可证文本，请参阅[LICENSE](https://github.com/wzshiming/bridge/blob/master/LICENSE)。  
