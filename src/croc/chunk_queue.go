package croc

import (
	"errors"
	"io"
	"os"
	"runtime"
	"sync"

	"github.com/schollz/croc/v11/src/adapt"
	"github.com/schollz/croc/v11/src/comm"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/utils"
)

// requestedChunkQueue assigns every requested file offset to exactly one
// worker. Workers may join after transfer start without changing ownership of
// chunks already claimed by another connection.
type requestedChunkQueue struct {
	mu        sync.Mutex
	offsets   []int64
	next      int
	completed int
	done      sync.Once
	onDone    func()
}

func newRequestedChunkQueue(ranges []int64, fileSize, chunkSize int64, onDone func()) *requestedChunkQueue {
	var offsets []int64
	if len(ranges) == 0 {
		count := utils.ChunkRangesCount(nil, fileSize, chunkSize)
		offsets = make([]int64, count)
		for i := range offsets {
			offsets[i] = int64(i) * chunkSize
		}
	} else {
		offsets = utils.ChunkRangesToChunks(ranges)
	}
	queue := &requestedChunkQueue{offsets: offsets, onDone: onDone}
	if len(offsets) == 0 {
		queue.signalDone()
	}
	return queue
}

func (q *requestedChunkQueue) claim() (int64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next >= len(q.offsets) {
		return 0, false
	}
	offset := q.offsets[q.next]
	q.next++
	return offset, true
}

func (q *requestedChunkQueue) complete() {
	q.mu.Lock()
	q.completed++
	finished := q.completed == len(q.offsets)
	q.mu.Unlock()
	if finished {
		q.signalDone()
	}
}

func (q *requestedChunkQueue) signalDone() {
	q.done.Do(func() {
		if q.onDone != nil {
			q.onDone()
		}
	})
}

func (c *Client) activeAdaptController() *adapt.Controller {
	c.adaptCtrlMu.RLock()
	ctrl := c.adaptCtrl
	c.adaptCtrlMu.RUnlock()
	return ctrl
}

func (c *Client) startSenderChunkQueue(attempt *transferAttemptState, file *os.File) {
	connections := c.connectionsSnapshot()
	if len(connections) > 0 {
		connections = connections[1:]
	}

	var ctrl *adapt.Controller
	if adapt.Mode(c.peerAdaptMode.Load()) != adapt.ModeOff {
		dataConns := 0
		for _, conn := range connections {
			if conn != nil {
				dataConns++
			}
		}
		if dataConns < 1 {
			dataConns = 1
		}
		wEnc := min(dataConns, runtime.NumCPU())
		wDec := wEnc
		if c.peerNumCPU > 0 && c.peerConns > 0 {
			wDec = min(c.peerConns, c.peerNumCPU)
		}
		isLocal := c.relayControlPeerToPeer
		ctrl = adapt.NewController(c.adaptCfg, wEnc, wDec, isLocal, c.handshakeRTT)
		if c.adaptCfg.EnableXform && c.adaptCfg.Mode == adapt.ModeV2 {
			var prefix [16384]byte
			n, err := file.ReadAt(prefix[:], 0)
			if n > 0 && (err == nil || errors.Is(err, io.EOF)) {
				ctrl.SeedFilePrefix(prefix[:n])
			}
		}
	}

	c.adaptCtrlMu.Lock()
	if c.adaptCtrl != nil {
		c.adaptCtrl.Close()
	}
	c.adaptCtrl = ctrl
	c.adaptCtrlMu.Unlock()

	queue := newRequestedChunkQueue(
		c.CurrentFileChunkRanges,
		c.FilesToTransfer[c.FilesToTransferCurrentNum].Size,
		models.TCP_BUFFER_SIZE/2,
		func() {
			log.Debug("closing file")
			if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				log.Errorf("error closing file: %v", err)
			}
			c.adaptCtrlMu.Lock()
			if c.adaptCtrl == ctrl && ctrl != nil {
				ctrl.Close()
				c.adaptCtrl = nil
			}
			c.adaptCtrlMu.Unlock()
		},
	)
	c.senderDataMu.Lock()
	c.senderChunkQueue = queue
	c.senderDataAttempt = attempt
	c.senderDataFile = file
	c.senderDataWorkers = make(map[*comm.Comm]struct{})
	c.senderWorkerSequence = 0
	c.senderDataMu.Unlock()

	for i, connection := range connections {
		if connection != nil {
			log.Debugf("starting sending over comm %d", i)
			c.startLateSenderWorker(connection)
		}
	}
}

func (c *Client) startLateSenderWorker(dataConn *comm.Comm) {
	if dataConn == nil {
		return
	}
	c.senderDataMu.Lock()
	queue, file, attempt := c.senderChunkQueue, c.senderDataFile, c.senderDataAttempt
	if queue == nil || file == nil || attempt == nil {
		c.senderDataMu.Unlock()
		return
	}
	if _, exists := c.senderDataWorkers[dataConn]; exists {
		c.senderDataMu.Unlock()
		return
	}
	c.senderDataWorkers[dataConn] = struct{}{}
	workerID := c.senderWorkerSequence
	c.senderWorkerSequence++
	c.senderDataMu.Unlock()
	go c.sendData(workerID, dataConn, file, queue, attempt)
}
