package mcpsync

// Snapshot 只读取已保存列表，不探测其他客户端。
func (s *Service) Snapshot() ([]Server, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.store.ReadRaw()
	if err != nil {
		return nil, "", err
	}
	file, err := decodeStoreFile(raw)
	if err != nil {
		return nil, "", err
	}
	return file.Servers, Revision(raw), nil
}

// Restore 只提交统一列表，保留本机应用记录和停用快照，分发由用户另行触发。
func (s *Service) Restore(revision string, servers []Server) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.readRevision(revision)
	if err != nil {
		return err
	}
	if err = ValidateServers(servers); err != nil {
		return err
	}
	file.Servers = servers
	_, err = s.store.writeFile(&file)
	return err
}
