# Servidor MCP Oracle Cloud

Servidor Model Context Protocol para a [Oracle Cloud Infrastructure](https://www.oracle.com/cloud/)
(OCI). Três tools no formato `action` + `data`, focados em **compute** e **rede**:
instâncias, imagens, shapes, VCNs, subnets, security lists, network security
groups, route tables e gateways. A saída é composta por tabelas Markdown.

## Tools

| Tool | Descrição |
|---|---|
| `oci_doc` | Documentação de todas as tools, actions e campos (em inglês) |
| `oci_search` | Lista recursos com filtros. Somente leitura |
| `oci_read` | Detalhe de um recurso por OCID, com regras, rotas e VNICs. Somente leitura |
| `oci_act` | Ações de energia em instância e mudanças de rede. Só é registrado com `OCI_ALLOW_ACT` |

### `oci_doc`

Devolve a documentação completa, sem precisar de credenciais. `data.topic`
opcional filtra a seção: `search`, `read`, `act`, `examples` ou `errors`.

```json
{ "topic": "act" }
```

O texto é em inglês de propósito — é o que o agente lê para decidir qual action
usar, e o vocabulário da API já é inglês.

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

Só é registrado quando `OCI_ALLOW_ACT` está ligado. Toda ação exige
`data.confirm = true`.

Energia de instância:

```json
{ "action": "start",
  "data": { "instance_id": "ocid1.instance.oc1..xxx", "confirm": true } }
```

`action` = `start`, `stop`, `softstop`, `reset`, `softreset`.

Rede completa, em uma chamada:

```json
{ "action": "network_create",
  "data": { "name": "lab", "cidr": "10.10.0.0/16",
            "subnet_cidr": "10.10.1.0/24", "public": true,
            "ports": [22, 443], "confirm": true } }
```

`network_create` executa, nesta ordem: VCN → internet gateway → route table
com `0.0.0.0/0` → security list (ingress TCP nas `ports`, egress liberado) →
subnet. Com `public: false`, pula o gateway e a rota, usa o security list com
origem restrita ao CIDR da VCN e marca a subnet com
`prohibit_public_ip_on_vnic`.

Campos de `data`: `name`, `cidr`, `subnet_cidr` (obrigatórios), `public`
(padrão `true`), `ports` (padrão `[22]`), `dns_label` (opcional) e
`compartment_id`.

Se um passo falhar, o erro indica a etapa e lista o que já foi criado — o OCI
não desfaz automaticamente, e a exclusão precisa ser na ordem inversa.

### Edição e exclusão de rede

Todas exigem `data.id` (OCID) e `confirm = true`. Os `*_delete` exigem também
`data.name`, que precisa bater com o display name real do recurso.

| `action` | `data` |
|---|---|
| `vcn_update` | `name` |
| `vcn_delete` | `id`, `name` |
| `subnet_update` | `name`, `route_table_id`, `dhcp_options_id`, `security_list_ids` |
| `subnet_delete` | `id`, `name` |
| `security_list_update` | `name`, `rules`, `replace` |
| `route_table_update` | `name`, `destination`, `target`, `description`, `replace` |
| `nsg_rule_add` | `rules`, `direction` (`ingress` padrão) |
| `nsg_rule_remove` | `rule_ids` |
| `gateway_update` | `name`, `enabled` (só internet gateway) |
| `gateway_delete` | `id`, `name` |
| `dhcp_update` | `name` |

`gateway_update` e `gateway_delete` descobrem o tipo pelo prefixo do OCID
(`internetgateway`, `natgateway`, `servicegateway`).

Cada item de `rules`:

```json
{ "protocol": "tcp", "source": "0.0.0.0/0", "port": 22, "description": "ssh" }
```

Sem `destination`, a regra é ingress; com `destination`, é egress.

`security_list_update` e `route_table_update` fazem **read-modify-write**: leem
as regras atuais e acrescentam as novas. Como `UpdateSecurityList` e
`UpdateRouteTable` substituem a coleção inteira, `replace: true` limpa antes de
aplicar. Já `nsg_rule_add` e `nsg_rule_remove` usam as operações granulares do
NSG, que são atômicas.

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
