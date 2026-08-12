/*
Package logrotate implementa rotação simples de arquivos de log por
tamanho, sem depender de bibliotecas externas. Mantém um único arquivo de
backup (.old): ao ultrapassar o limite, o arquivo atual vira ".old"
(sobrescrevendo o anterior) e um novo arquivo é iniciado do zero.
*/
package logrotate

import (
	"fmt"
	"os"
	"sync"
	"time"
)

/*
DefaultMaxBytes é o limite padrão por arquivo de log (20MB) antes de
rotacionar. Esses logs são só para diagnóstico (saída do ffmpeg), então
não há necessidade de reter histórico extenso.
*/
const DefaultMaxBytes int64 = 20 * 1024 * 1024

// Open abre (criando se necessário) o arquivo de log em modo append, rotacionando primeiro se o arquivo já existente ultrapassar maxBytes.
func Open(path string, maxBytes int64) (*os.File, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if info, err := os.Stat(path); err == nil && info.Size() > maxBytes {
		os.Rename(path, path+".old") // melhor esforço: se falhar, só cresce mais um pouco até a próxima checagem
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
}

/*
RotateIfNeeded verifica o tamanho do arquivo já aberto e, se ultrapassar
maxBytes, fecha, rotaciona (current -> .old) e reabre um arquivo novo,
retornando o *os.File atualizado. Útil para chamar periodicamente durante
uma sessão longa do ffmpeg, sem esperar o próximo restart do processo.
*/
func RotateIfNeeded(f *os.File, path string, maxBytes int64) (*os.File, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	info, err := f.Stat()
	if err != nil {
		return f, err
	}
	if info.Size() <= maxBytes {
		return f, nil
	}
	f.Close()
	os.Rename(path, path+".old")
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
}

/*
Writer encapsula um arquivo de log rotacionável com acesso seguro para uso
concorrente. Chamar Rotate() enquanto outra goroutine faz WriteLine() não
causa vazamento de file descriptor nem corrida — ambos passam pelo mesmo
mutex, e o ponteiro do arquivo atual sempre fica coerente com o que Close()
eventualmente fecha.
*/
type Writer struct {
	mu      sync.Mutex
	f       *os.File
	path    string
	maxSize int64
}

// NewWriter abre (rotacionando se necessário) e retorna um Writer pronto para uso.
func NewWriter(path string, maxSize int64) (*Writer, error) {
	f, err := Open(path, maxSize)
	if err != nil {
		return nil, err
	}
	return &Writer{f: f, path: path, maxSize: maxSize}, nil
}

// WriteLine escreve uma linha com timestamp, no formato usado pelos logs de ffmpeg.
func (w *Writer) WriteLine(msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Fprintf(w.f, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}

// Rotate verifica o tamanho atual e rotaciona se necessário.
func (w *Writer) Rotate() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if rotated, err := RotateIfNeeded(w.f, w.path, w.maxSize); err == nil {
		w.f = rotated
	}
}

// Close fecha o arquivo atualmente em uso pelo Writer.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.f.Close()
}
