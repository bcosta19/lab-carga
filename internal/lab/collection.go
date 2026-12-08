package lab

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// CollectionReport distinguishes an empty measurement from missing evidence.
type CollectionStatus struct {
	Status string `json:"estado"`
	Detail string `json:"motivo,omitempty"`
}

type CollectionReport map[string]CollectionStatus

func readCollection(file string) CollectionReport {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var report CollectionReport
	if json.Unmarshal(b, &report) != nil {
		return nil
	}
	return report
}

func (c *runRunner) startCollection(base string) {
	c.collectionFile = filepath.Join(c.outDir, base+"-coleta.json")
	c.collection = CollectionReport{}
	for _, key := range []string{"banco_esperas", "php_status", "php_kernel", "banco_log", "app_log", "stats"} {
		c.collection[key] = CollectionStatus{Status: "indisponivel", Detail: "A coleta não foi concluída nesta rodada."}
	}
	c.saveCollection()
}

func (c *runRunner) recordCollection(key, status, detail string) {
	if c.collection == nil {
		return
	}
	next := CollectionStatus{Status: status, Detail: detail}
	previous := c.collection[key]
	// A later successful sample must not conceal an earlier collection failure.
	if previous == next || previous.Status == "erro" || (previous.Status == "ok" && status == "indisponivel") {
		return
	}
	c.collection[key] = next
	c.saveCollection()
	if status == "erro" && c.log != nil {
		fmt.Fprintf(c.log, "aviso: coleta %s incompleta: %s\n", key, detail)
	}
}

func (c *runRunner) saveCollection() {
	b, err := json.MarshalIndent(c.collection, "", "  ")
	if err == nil {
		err = os.WriteFile(c.collectionFile, b, 0o644)
	}
	if err != nil && c.log != nil {
		fmt.Fprintln(c.log, "aviso: não foi possível gravar a cobertura da coleta desta rodada")
	}
}
