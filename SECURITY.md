# Política de Segurança

## Modelo de ameaça

O **Lab de carga** foi projetado para rodar em **rede interna / privada** (ou em loopback no modo `--demo`), executando containers Docker isolados para testes de carga de aplicações Laravel. Não exponha o painel diretamente à internet pública sem camada adicional de rede/autenticação.

## Reportando vulnerabilidades

Se encontrar uma falha de segurança, **não abra uma issue pública**.

- Use o canal **Security Advisories** do GitHub neste repositório ou envie os detalhes para o mantenedor por contato privado.
- Inclua os passos para reprodução, a versão do binário (`lab-carga versao`) e o impacto estimado.
