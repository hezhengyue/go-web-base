package middleware

import "net/http"

// statusRecorder captures the status code and whether a response has been
// committed. Unwrap keeps http.ResponseController / Flusher working for
// downstream handlers.
type statusRecorder struct {
	http.ResponseWriter
	status    int
	written   int
	committed bool
}

func newStatusRecorder(w http.ResponseWriter) *statusRecorder {
	return &statusRecorder{ResponseWriter: w, status: http.StatusOK}
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.committed {
		return
	}
	s.status = code
	s.committed = true
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(p []byte) (int, error) {
	if !s.committed {
		s.WriteHeader(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(p)
	s.written += n
	return n, err
}

// Unwrap exposes the underlying writer to standard-library helpers.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Flush preserves streaming support for downstream handlers.
func (s *statusRecorder) Flush() {
	if !s.committed {
		s.WriteHeader(http.StatusOK)
	}
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Committed() bool { return s.committed }
func (s *statusRecorder) Status() int     { return s.status }
func (s *statusRecorder) Bytes() int      { return s.written }
