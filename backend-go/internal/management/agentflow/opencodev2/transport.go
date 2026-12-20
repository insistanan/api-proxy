package opencodev2

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// 同一条 TCP 连接先获取服务信息，再交给连接池。端口被其他服务接管后必须重新核验。
func (c *connection) dialVerified(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" || address != c.address {
		return nil, errIdentity
	}
	reg, err := readRegistration(c.file)
	if err != nil {
		return nil, err
	}
	if reg != c.reg {
		return nil, errChanged
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := c.verifySocket(ctx, conn); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return conn, nil
}

func (c *connection) verifySocket(ctx context.Context, conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	req, err := c.infoRequest(ctx)
	if err != nil {
		return err
	}
	if err := req.Write(conn); err != nil {
		return err
	}
	reader := bufio.NewReader(io.LimitReader(conn, 128<<10))
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return errIdentity
	}
	if err := c.checkInfo(resp); err != nil {
		return err
	}
	if resp.Close || reader.Buffered() != 0 {
		return errIdentity
	}
	return conn.SetDeadline(time.Time{})
}
