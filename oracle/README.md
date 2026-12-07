# Servidor MCP Oracle Cloud

Servidor Model Context Protocol para a [Oracle Cloud Infrastructure](https://www.oracle.com/cloud/)
(OCI). Três tools no formato `action` + `data`, focados em **compute** e **rede**:
instâncias, imagens, shapes, VCNs, subnets, security lists, network security
groups, route tables e gateways. A saída é composta por tabelas Markdown.

## Tools

| Tool | Descrição |
|---|---|
| `oci_search` | Lista recursos com filtros. Somente leitura |
| `oci_read` | Detalhe de um recurso por OCID, com regras, rotas e VNICs. Somente leitura |
| `oci_act` | Ações de energia em instância. Só é registrado com `OCI_ALLOW_ACT` |

### `oci_search`

```json
{ "action": "subnets",
  "data": { "vcn_id": "ocid1.vcn.oc1..aaa", "lifecycle_state": "AVAILABLE", "limit": 20 } }
```

`action` = `instances`, `images`, `shapes`, `vcns`, `subnets`, `security_lists`,
`nsgs`, `route_tables`, `internet_gateways`, `nat_gateways`, `service_gateways`.

| `action` | Colunas |
|---|---|
| `instances` | `name`, `state`, `shape`, `ad`, `id` |
| `images` | `name`, `os`, `version`, `state`, `id` |
| `shapes` | `shape`, `ocpus`, `memory (gb)` |
| `vcns` | `name`, `cidr`, `state`, `dns`, `id` |
| `subnets` | `name`, `cidr`, `state`, `ad`, `id` |
| `security_lists` | `name`, `state`, `ingress`, `egress`, `id` |
| `nsgs` | `name`, `state`, `id` |
| `route_tables` | `name`, `state`, `routes`, `id` |
| `internet_gateways` | `name`, `state`, `id` |
| `nat_gateways` | `name`, `state`, `id` |
| `service_gateways` | `name`, `state`, `id` |

`data`: `compartment_id`, `vcn_id`, `display_name` (match exato no OCI),
`lifecycle_state`, `availability_domain` (obrigatório em `shapes`), `limit`
(padrão 50, máximo 100) e `page`.

Quando há mais resultados, a resposta termina com `next_page: <token>` — reenvie
em `data.page`.

`instances` não retorna IP: os IPs aparecem em `oci_read`.

### `oci_read`

```json
{ "action": "instances", "data": { "id": "ocid1.instance.oc1..xxx" } }
```

`action` = `instances`, `vcns`, `subnets`, `security_lists`, `nsgs`,
`route_tables`, `internet_gateways`, `nat_gateways`, `service_gateways`.

`security_lists`, `nsgs` e `route_tables` trazem as regras em tabela (NSG via
`ListNetworkSecurityGroupSecurityRules`). `instances` traz as VNICs com IP
privado, IP público, subnet, NSGs e MAC.

### `oci_act`

Só é registrado quando `OCI_ALLOW_ACT` está ligado.

```json
{ "action": "start",
  "data": { "instance_id": "ocid1.instance.oc1..xxx", "confirm": true } }
```

`action` = `start`, `stop`, `softstop`, `reset`, `softreset`. Exige
`data.confirm = true`.

## Build

O `go.sum` do OCI SDK é gerado no primeiro `go mod tidy`:

```sh
cd ..
task format:oracle     # gofmt + go mod tidy + go vet
task build:oracle      # -> ../dist/oracle-mcp.exe
```

## Variáveis de ambiente

| Variável | Padrão | Descrição |
|---|---|---|
| `OCI_CONFIG_FILE` | `~/.oci/config` | Caminho do arquivo de credenciais |
| `OCI_PROFILE` | `DEFAULT` | Perfil dentro do arquivo |
| `OCI_COMPARTMENT_ID` | – | Compartment padrão quando `data.compartment_id` é omitido |
| `OCI_TIMEOUT_SECONDS` | `60` | Timeout das chamadas ao OCI |
| `OCI_ALLOW_ACT` | desligado | `1`/`true`/`yes`/`on` registra o `oci_act` |

Autenticação: o servidor usa `~/.oci/config` (mesmo arquivo do OCI CLI). Em
ambiente sem arquivo, use as variáveis lidas por
`common.ConfigurationProviderEnvironmentVariables("OCI", "")`:
`OCI_tenancy_ocid`, `OCI_user_ocid`, `OCI_fingerprint`, `OCI_private_key_path` e
`OCI_region` (o prefixo é literalmente `OCI_`).

Os logs ficam em `~/.local/share/mcp/oracle/logs` (no Windows:
`%USERPROFILE%\.local\share\mcp\oracle\logs`).
